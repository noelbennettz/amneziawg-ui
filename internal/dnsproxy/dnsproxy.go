// Package dnsproxy answers DNS queries on the tunnel addresses of a server
// and forwards them to the resolver the container itself uses.
//
// The point is the same as Docker's embedded resolver: a client should not
// have to be given a public DNS address that may or may not be reachable from
// the network the panel happens to run in. The server already has a working
// resolver in /etc/resolv.conf; this package gives the clients a way to use it
// without exposing a resolver on the host's public interface.
//
// The forwarder is built around one persistent UDP socket per upstream and a
// small pending table. A query is written to the socket and stays in the table
// as a cheap entry until its answer arrives; it does not own a goroutine, a
// socket or a 64 KiB buffer of its own. Identical questions share one entry
// and one upstream exchange, expired entries can be served stale while a
// refresh runs, and a slow upstream is hedged against the next one.
package dnsproxy

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// DefaultPort is the DNS port a client config can name. wg-quick and the
// mobile clients write a bare address into DNS, so the listener has to be on
// the standard port.
const DefaultPort = 53

const (
	defaultResolvConf = "/etc/resolv.conf"
	defaultTimeout    = 5 * time.Second
	defaultRefresh    = 30 * time.Second
	defaultStale      = 5 * time.Minute
	// prefetchMargin is how close to expiry a cached answer is refreshed in the
	// background when it is asked for again. The client still gets the fresh
	// answer; the next question gets the renewed one.
	prefetchMargin = 5 * time.Second
	// maxReadersPerSocket bounds how many goroutines read one UDP listener.
	// Reading and dispatching is cheap, so a small number of readers keeps a
	// multi-core box busy without creating a goroutine per query.
	maxReadersPerSocket = 4
	// maxTCPInFlight bounds how many queries one TCP connection may have
	// outstanding. A query beyond it waits in the kernel's receive queue
	// (TCP backpressure) rather than growing a writer queue in memory or
	// being dropped; 64 covers normal pipelining generously.
	maxTCPInFlight = 64
	// tcpIdleTimeout is how long a TCP connection may sit without a query
	// before it is closed.
	tcpIdleTimeout = 30 * time.Second
)

// Options tunes a Forwarder. The zero value is what the panel runs with.
type Options struct {
	// Port is the listening port. 0 means DefaultPort; a negative value
	// means an ephemeral port, which is what tests use to avoid needing
	// CAP_NET_BIND_SERVICE.
	Port int

	// ResolvConf is where the upstream nameservers are read from.
	ResolvConf string

	// UpstreamPort is the port queried on every upstream. 0 means the
	// standard 53; tests point it at a fake resolver on an ephemeral port.
	UpstreamPort int

	// Timeout bounds one query end to end.
	Timeout time.Duration

	// Refresh is how often ResolvConf is read again.
	Refresh time.Duration

	// StaleWindow is how long an expired answer may still be served while a
	// background refresh runs. Zero means defaultStale; a negative value
	// disables stale answers.
	StaleWindow time.Duration

	// MaxConcurrent bounds how many upstream calls may be active at once.
	// Zero means no fixed ceiling: the pending table is small enough that the
	// server's own memory is the bound. A positive value is an explicit
	// admission limit - excess queries wait in a lightweight queue and are
	// sent when a slot frees; they are never dropped for being over it.
	MaxConcurrent int

	// CacheSize is how many answers are kept for their TTL. 0 means
	// defaultCacheSize; a negative value turns the cache off, leaving only
	// the upstreams (and the tests that count their queries).
	CacheSize int
}

// Forwarder is a DNS proxy for one server's tunnel addresses. It listens on
// UDP and TCP, because a client that gets a truncated UDP answer retries over
// TCP.
type Forwarder struct {
	addresses []string
	options   Options

	mu        sync.RWMutex
	upstreams []string
	udp       []*net.UDPConn
	tcp       []net.Listener

	tcpConns sync.Map // net.Conn -> struct{}

	// cache is the answers already seen, nil when the cache is off.
	cache *answerCache

	closeOnce sync.Once
	done      chan struct{}

	// stateMu guards everything a query touches between arrival and answer:
	// the persistent upstream sockets, the pending attempts, the coalescing
	// table and the admission queue.
	stateMu      sync.Mutex
	stopped      bool
	sockets      []*upstreamSocket
	socketByAddr map[string]*upstreamSocket
	inflight     map[cacheKey]*inflightCall
	calls        map[*inflightCall]struct{}
	queue        []*inflightCall
	active       int
}

// upstreamSocket is one persistent connected UDP socket to a nameserver. Its
// pending map maps the upstream-side query id back to the call waiting for the
// answer; the ids are ours, so concurrent queries can share the socket without
// colliding with whatever id the client used.
type upstreamSocket struct {
	addr    string
	conn    *net.UDPConn
	pending map[uint16]*upstreamAttempt
	nextID  uint16
}

type upstreamAttempt struct {
	call *inflightCall
}

// waiter is one client waiting for an answer. The query is kept for the
// SERVFAIL path (it carries the client's id, question and RD bit); the parsed
// question and id rebuild a coalesced answer for this particular client.
type waiter struct {
	query     []byte
	question  dnsmessage.Question
	id        uint16
	cacheable bool
	reply     func([]byte)
}

// inflightCall is one question being answered upstream. All waiters for the
// same question point at one call. It is what the pending table holds instead
// of a goroutine per query.
type inflightCall struct {
	query     []byte
	key       cacheKey
	question  dnsmessage.Question
	id        uint16
	cacheable bool
	keyed     bool
	waiters   []waiter

	attempts     map[*upstreamSocket]uint16
	nextUpstream int
	started      bool
	finished     bool
	hedgeTimer   *time.Timer
	timeoutTimer *time.Timer
}

// delivery is a finished call handed out after stateMu is released, so
// writing answers to clients never runs under the state lock.
type delivery struct {
	waiters  []waiter
	response []byte
}

// New returns a forwarder that will listen on addresses (IPs, not host:port).
func New(addresses []string, options Options) *Forwarder {
	if options.Port == 0 {
		options.Port = DefaultPort
	}
	if options.ResolvConf == "" {
		options.ResolvConf = defaultResolvConf
	}
	if options.Timeout <= 0 {
		options.Timeout = defaultTimeout
	}
	if options.Refresh <= 0 {
		options.Refresh = defaultRefresh
	}
	if options.StaleWindow == 0 {
		options.StaleWindow = defaultStale
	} else if options.StaleWindow < 0 {
		options.StaleWindow = 0
	}
	if options.MaxConcurrent < 0 {
		options.MaxConcurrent = 0
	}

	f := &Forwarder{
		addresses:    append([]string(nil), addresses...),
		options:      options,
		done:         make(chan struct{}),
		socketByAddr: map[string]*upstreamSocket{},
		inflight:     map[cacheKey]*inflightCall{},
		calls:        map[*inflightCall]struct{}{},
	}
	switch {
	case options.CacheSize < 0:
	case options.CacheSize == 0:
		f.cache = newAnswerCache(defaultCacheSize)
	default:
		f.cache = newAnswerCache(options.CacheSize)
	}

	return f
}

// Start binds every address and starts answering. It returns an error when
// any address could not be bound; listeners that did start keep running, and
// ListenAddresses reports what is actually there.
func (f *Forwarder) Start() error {
	f.refreshUpstreams()

	var errs []error
	var udpConns []*net.UDPConn
	var tcpListeners []net.Listener
	for _, address := range f.addresses {
		addr, err := netip.ParseAddr(strings.TrimSpace(address))
		if err != nil {
			errs = append(errs, fmt.Errorf("listen address %q: %w", address, err))
			continue
		}

		network := "udp4"
		tcpNetwork := "tcp4"
		if addr.Is6() {
			network = "udp6"
			tcpNetwork = "tcp6"
		}
		port := f.listenPort()

		if port == 0 {
			// Ephemeral ports are picked by the UDP bind and then reused for
			// TCP; another process can take that port between the two binds,
			// so retry the pair a few times instead of failing the listener.
			var udpConn *net.UDPConn
			var tcpListener net.Listener
			var bindErr error
			for range 20 {
				udpConn, bindErr = net.ListenUDP(network, &net.UDPAddr{IP: net.IP(addr.AsSlice())})
				if bindErr != nil {
					continue
				}
				chosen := udpConn.LocalAddr().(*net.UDPAddr).Port
				tcpListener, bindErr = net.ListenTCP(tcpNetwork, &net.TCPAddr{IP: net.IP(addr.AsSlice()), Port: chosen})
				if bindErr == nil {
					break
				}
				_ = udpConn.Close()
				udpConn = nil
			}
			if udpConn != nil {
				f.mu.Lock()
				f.udp = append(f.udp, udpConn)
				f.mu.Unlock()
				udpConns = append(udpConns, udpConn)
			} else if bindErr != nil {
				errs = append(errs, fmt.Errorf("udp %s: %w", address, bindErr))
			}
			if tcpListener != nil {
				f.mu.Lock()
				f.tcp = append(f.tcp, tcpListener)
				f.mu.Unlock()
				tcpListeners = append(tcpListeners, tcpListener)
			} else if bindErr != nil {
				errs = append(errs, fmt.Errorf("tcp %s: %w", address, bindErr))
			}
			continue
		}

		udpConn, err := net.ListenUDP(network, &net.UDPAddr{IP: net.IP(addr.AsSlice()), Port: port})
		if err != nil {
			errs = append(errs, fmt.Errorf("udp %s: %w", address, err))
		} else {
			f.mu.Lock()
			f.udp = append(f.udp, udpConn)
			f.mu.Unlock()
			udpConns = append(udpConns, udpConn)
		}

		tcpListener, err := net.ListenTCP(tcpNetwork, &net.TCPAddr{IP: net.IP(addr.AsSlice()), Port: port})
		if err != nil {
			errs = append(errs, fmt.Errorf("tcp %s: %w", address, err))
		} else {
			f.mu.Lock()
			f.tcp = append(f.tcp, tcpListener)
			f.mu.Unlock()
			tcpListeners = append(tcpListeners, tcpListener)
		}
	}

	startErr := errors.Join(errs...)
	if len(f.ListenAddresses()) == 0 {
		f.Stop()
		if startErr == nil {
			startErr = errors.New("no DNS listener could be bound")
		}
		return startErr
	}

	// Build the upstream sockets before the readers can accept a query, so
	// the first question does not race an empty socket list.
	f.syncUpstreamSockets()
	for _, conn := range udpConns {
		for range udpReaders() {
			go f.serveUDP(conn)
		}
	}
	for _, tcpListener := range tcpListeners {
		go f.serveTCP(tcpListener)
	}
	go f.refreshLoop()
	return startErr
}

func udpReaders() int {
	n := runtime.GOMAXPROCS(0)
	if n < 1 {
		return 1
	}
	if n > maxReadersPerSocket {
		return maxReadersPerSocket
	}
	return n
}

// Stop closes every listener, upstream socket and pending query. Queries
// already in flight time out on their own timers; stopping a server is not
// held up by a client that stopped reading.
func (f *Forwarder) Stop() {
	f.closeOnce.Do(func() {
		close(f.done)

		f.mu.Lock()
		udp := f.udp
		tcp := f.tcp
		f.udp = nil
		f.tcp = nil
		f.mu.Unlock()

		for _, conn := range udp {
			_ = conn.Close()
		}
		for _, listener := range tcp {
			_ = listener.Close()
		}
		f.tcpConns.Range(func(key, _ any) bool {
			_ = key.(net.Conn).Close()
			return true
		})

		f.stateMu.Lock()
		f.stopped = true
		for _, sock := range f.sockets {
			_ = sock.conn.Close()
		}
		f.sockets = nil
		f.socketByAddr = map[string]*upstreamSocket{}
		for call := range f.calls {
			stopTimer(call.hedgeTimer)
			stopTimer(call.timeoutTimer)
		}
		f.calls = map[*inflightCall]struct{}{}
		f.inflight = map[cacheKey]*inflightCall{}
		f.queue = nil
		f.stateMu.Unlock()
	})
}

func stopTimer(t *time.Timer) {
	if t != nil {
		t.Stop()
	}
}

// ListenAddresses is what actually bound, as "ip:port". UDP and TCP share a
// port, so the pair is one entry; a forwarder that lost one of the two still
// reports the one it kept.
func (f *Forwarder) ListenAddresses() []string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	seen := map[string]bool{}
	out := make([]string, 0, len(f.udp)+len(f.tcp))
	add := func(address string) {
		if !seen[address] {
			seen[address] = true
			out = append(out, address)
		}
	}
	for _, conn := range f.udp {
		add(conn.LocalAddr().String())
	}
	for _, listener := range f.tcp {
		add(listener.Addr().String())
	}
	return out
}

// Upstreams is the resolver list read from /etc/resolv.conf.
func (f *Forwarder) Upstreams() []string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return append([]string(nil), f.upstreams...)
}

func (f *Forwarder) listenPort() int {
	if f.options.Port < 0 {
		return 0
	}
	return f.options.Port
}

func (f *Forwarder) upstreamPort() int {
	if f.options.UpstreamPort == 0 {
		return DefaultPort
	}
	return f.options.UpstreamPort
}

func (f *Forwarder) refreshLoop() {
	ticker := time.NewTicker(f.options.Refresh)
	defer ticker.Stop()
	for {
		select {
		case <-f.done:
			return
		case <-ticker.C:
			f.refreshUpstreams()
			f.syncUpstreamSockets()
		}
	}
}

// Nameservers reads the resolver addresses out of a resolv.conf. It keeps
// loopback entries: inside a container 127.0.0.11 is Docker's embedded
// resolver, which is exactly the one the panel should use. It drops the
// unspecified address, which is not a resolver.
func Nameservers(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}

	seen := map[string]bool{}
	var out []string
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if i := strings.IndexAny(line, "#;"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "nameserver" {
			continue
		}
		addr, err := netip.ParseAddr(fields[1])
		if err != nil || addr.IsUnspecified() {
			continue
		}
		canonical := addr.String()
		if seen[canonical] {
			continue
		}
		seen[canonical] = true
		out = append(out, canonical)
	}
	return out
}

// syncUpstreamSockets makes the persistent upstream sockets match the current
// nameserver list. Sockets that stayed are reused, new ones are opened, and
// removed ones are closed.
func (f *Forwarder) syncUpstreamSockets() {
	wanted := f.Upstreams()
	f.stateMu.Lock()
	defer f.stateMu.Unlock()
	if f.stopped {
		return
	}

	keep := make(map[string]bool, len(wanted))
	var ordered []*upstreamSocket
	for _, upstream := range wanted {
		keep[upstream] = true
		if sock, ok := f.socketByAddr[upstream]; ok {
			ordered = append(ordered, sock)
			continue
		}
		sock, err := f.openUpstreamLocked(upstream)
		if err != nil {
			// A nameserver that cannot be dialled is skipped here; the other
			// upstreams still answer, and the next refresh tries it again.
			continue
		}
		f.socketByAddr[upstream] = sock
		ordered = append(ordered, sock)
	}
	for addr, sock := range f.socketByAddr {
		if !keep[addr] {
			_ = sock.conn.Close()
			delete(f.socketByAddr, addr)
		}
	}
	f.sockets = ordered
}

func (f *Forwarder) openUpstreamLocked(upstream string) (*upstreamSocket, error) {
	address, err := net.ResolveUDPAddr("udp", net.JoinHostPort(upstream, strconv.Itoa(f.upstreamPort())))
	if err != nil {
		return nil, err
	}
	conn, err := net.DialUDP("udp", nil, address)
	if err != nil {
		return nil, err
	}
	sock := &upstreamSocket{
		addr:    upstream,
		conn:    conn,
		pending: map[uint16]*upstreamAttempt{},
	}
	go f.readUpstream(sock)
	return sock, nil
}

func (f *Forwarder) readUpstream(sock *upstreamSocket) {
	buf := make([]byte, 65535)
	for {
		n, err := sock.conn.Read(buf)
		if err != nil {
			return
		}
		if n < 12 {
			continue
		}
		packet := append([]byte(nil), buf[:n]...)
		f.handleUpstreamResponse(sock, packet)
	}
}

func (f *Forwarder) handleUpstreamResponse(sock *upstreamSocket, packet []byte) {
	if len(packet) < 2 {
		return
	}
	id := binary.BigEndian.Uint16(packet[:2])

	f.stateMu.Lock()
	if f.stopped {
		f.stateMu.Unlock()
		return
	}
	attempt, ok := sock.pending[id]
	if !ok {
		f.stateMu.Unlock()
		return
	}
	delete(sock.pending, id)
	call := attempt.call
	if call == nil || call.finished {
		f.stateMu.Unlock()
		return
	}
	delete(call.attempts, sock)

	if isTruncated(packet) {
		// A truncated UDP answer has to be retried over TCP. This is the
		// rare path, so it gets a goroutine of its own rather than putting
		// TCP I/O in front of the shared UDP reader.
		f.stateMu.Unlock()
		go f.resolveTruncated(call, packet)
		return
	}

	var dels []delivery
	f.finishCallLocked(call, packet, &dels)
	f.stateMu.Unlock()
	f.deliverAll(dels)
}

func isTruncated(packet []byte) bool {
	// The TC bit is bit 9 of the 16-bit flags field, i.e. 0x02 of byte 2.
	return len(packet) >= 4 && packet[2]&0x02 != 0
}

func (f *Forwarder) resolveTruncated(call *inflightCall, truncated []byte) {
	for _, upstream := range f.Upstreams() {
		response, err := exchangeTCP(upstream, f.upstreamPort(), call.query, f.options.Timeout)
		if err == nil {
			f.completeWithResponse(call, response)
			return
		}
	}
	f.completeWithResponse(call, truncated)
}

func (f *Forwarder) completeWithResponse(call *inflightCall, response []byte) {
	f.stateMu.Lock()
	if f.stopped || call.finished {
		f.stateMu.Unlock()
		return
	}
	var dels []delivery
	f.finishCallLocked(call, response, &dels)
	f.stateMu.Unlock()
	f.deliverAll(dels)
}

// dispatch is the one entry point for both UDP and TCP queries. It answers
// from the cache inline when it can, joins an existing in-flight call when the
// question is already on its way upstream, or registers a new call and returns
// immediately - the answer is written later by the upstream reader or a timer.
func (f *Forwarder) dispatch(query []byte, reply func([]byte)) {
	key, question, id, cacheable := cacheKeyFor(query)

	f.stateMu.Lock()
	if f.stopped {
		f.stateMu.Unlock()
		reply(servfail(query))
		return
	}

	if f.cache != nil && cacheable {
		response, stale, hit, remaining := f.cache.lookup(key, question, id, f.options.StaleWindow)
		if hit {
			var dels []delivery
			if stale || (remaining > 0 && remaining <= prefetchMargin) {
				if _, waiting := f.inflight[key]; !waiting {
					f.startRefreshLocked(query, key, question, id, &dels)
				}
			}
			f.stateMu.Unlock()
			reply(response)
			f.deliverAll(dels)
			return
		}

		if call, ok := f.inflight[key]; ok {
			call.waiters = append(call.waiters, waiter{
				query: query, question: question, id: id, cacheable: true, reply: reply,
			})
			f.stateMu.Unlock()
			return
		}

		call := f.newCallLocked(query, key, question, id, true, true)
		call.waiters = append(call.waiters, waiter{
			query: query, question: question, id: id, cacheable: true, reply: reply,
		})
		f.inflight[key] = call
		var dels []delivery
		f.enqueueOrStartLocked(call, &dels)
		f.stateMu.Unlock()
		f.deliverAll(dels)
		return
	}

	call := f.newCallLocked(query, cacheKey{}, question, id, false, false)
	call.waiters = append(call.waiters, waiter{
		query: query, question: question, id: id, cacheable: false, reply: reply,
	})
	var dels []delivery
	f.enqueueOrStartLocked(call, &dels)
	f.stateMu.Unlock()
	f.deliverAll(dels)
}

func (f *Forwarder) newCallLocked(query []byte, key cacheKey, question dnsmessage.Question, id uint16, cacheable, keyed bool) *inflightCall {
	call := &inflightCall{
		query:     query,
		key:       key,
		question:  question,
		id:        id,
		cacheable: cacheable,
		keyed:     keyed,
		attempts:  map[*upstreamSocket]uint16{},
	}
	f.calls[call] = struct{}{}
	return call
}

// startRefreshLocked starts a background refresh with no waiter: its only job
// is to update the cache, and its failure is silent because the stale answer
// already went out.
func (f *Forwarder) startRefreshLocked(query []byte, key cacheKey, question dnsmessage.Question, id uint16, dels *[]delivery) {
	call := f.newCallLocked(query, key, question, id, true, true)
	f.inflight[key] = call
	f.enqueueOrStartLocked(call, dels)
}

// enqueueOrStartLocked respects the optional MaxConcurrent limit by queuing
// lightweight calls - it never drops them for being over the limit.
func (f *Forwarder) enqueueOrStartLocked(call *inflightCall, dels *[]delivery) {
	if f.options.MaxConcurrent > 0 && f.active >= f.options.MaxConcurrent {
		f.queue = append(f.queue, call)
		// A queued call still has a deadline: if the limit is reached because
		// an upstream is stuck, an unlimited wait would only hide the problem.
		call.timeoutTimer = time.AfterFunc(f.options.Timeout, func() { f.timeoutCall(call) })
		return
	}
	f.startCallLocked(call, dels)
}

func (f *Forwarder) startCallLocked(call *inflightCall, dels *[]delivery) {
	if call.finished {
		return
	}
	call.started = true
	f.active++
	stopTimer(call.timeoutTimer)
	call.timeoutTimer = time.AfterFunc(f.options.Timeout, func() { f.timeoutCall(call) })
	if !f.sendNextLocked(call) {
		f.finishCallLocked(call, nil, dels)
		return
	}
	if call.nextUpstream < len(f.sockets) {
		call.hedgeTimer = time.AfterFunc(f.hedgeDelay(), func() { f.hedgeCall(call) })
	}
}

// sendNextLocked writes the query to the next unattempted upstream socket. It
// returns false when no upstream could take it.
func (f *Forwarder) sendNextLocked(call *inflightCall) bool {
	for call.nextUpstream < len(f.sockets) {
		sock := f.sockets[call.nextUpstream]
		call.nextUpstream++

		id, ok := sock.allocID()
		if !ok {
			continue
		}
		query := append([]byte(nil), call.query...)
		binary.BigEndian.PutUint16(query[:2], id)
		sock.pending[id] = &upstreamAttempt{call: call}
		call.attempts[sock] = id
		if _, err := sock.conn.Write(query); err != nil {
			delete(sock.pending, id)
			delete(call.attempts, sock)
			continue
		}
		return true
	}
	return false
}

func (s *upstreamSocket) allocID() (uint16, bool) {
	for range 65536 {
		id := s.nextID
		s.nextID++
		if _, used := s.pending[id]; !used {
			return id, true
		}
	}
	return 0, false
}

func (f *Forwarder) hedgeDelay() time.Duration {
	delay := f.options.Timeout / 4
	if delay > 250*time.Millisecond {
		delay = 250 * time.Millisecond
	}
	if delay < 10*time.Millisecond {
		delay = 10 * time.Millisecond
	}
	return delay
}

// hedgeCall sends the same question to the next upstream when the current
// attempts have been silent for hedgeDelay.
func (f *Forwarder) hedgeCall(call *inflightCall) {
	var dels []delivery
	f.stateMu.Lock()
	if f.stopped || call.finished || !call.started || call.nextUpstream >= len(f.sockets) {
		f.stateMu.Unlock()
		return
	}
	if !f.sendNextLocked(call) {
		f.finishCallLocked(call, nil, &dels)
	} else if call.nextUpstream < len(f.sockets) {
		call.hedgeTimer = time.AfterFunc(f.hedgeDelay(), func() { f.hedgeCall(call) })
	}
	f.stateMu.Unlock()
	f.deliverAll(dels)
}

func (f *Forwarder) timeoutCall(call *inflightCall) {
	f.stateMu.Lock()
	if f.stopped || call.finished {
		f.stateMu.Unlock()
		return
	}
	var dels []delivery
	f.finishCallLocked(call, nil, &dels)
	f.stateMu.Unlock()
	f.deliverAll(dels)
}

// finishCallLocked removes a call from every table, optionally caches its
// answer, and hands its waiters a delivery. Caller holds stateMu.
func (f *Forwarder) finishCallLocked(call *inflightCall, response []byte, dels *[]delivery) {
	if call.finished {
		return
	}
	call.finished = true
	stopTimer(call.hedgeTimer)
	stopTimer(call.timeoutTimer)
	for sock, id := range call.attempts {
		delete(sock.pending, id)
	}
	call.attempts = nil
	if call.keyed {
		delete(f.inflight, call.key)
	}
	delete(f.calls, call)
	if response != nil && call.cacheable && f.cache != nil {
		f.cache.put(call.key, response)
	}
	if len(call.waiters) > 0 {
		*dels = append(*dels, delivery{waiters: call.waiters, response: response})
		call.waiters = nil
	}
	if call.started {
		call.started = false
		f.active--
	} else {
		// It was queued: drop it from the queue so a timed-out entry does not
		// sit there holding its waiters.
		for i, queued := range f.queue {
			if queued == call {
				f.queue = append(f.queue[:i], f.queue[i+1:]...)
				break
			}
		}
	}
	f.pumpQueueLocked(dels)
}

func (f *Forwarder) pumpQueueLocked(dels *[]delivery) {
	for len(f.queue) > 0 && (f.options.MaxConcurrent <= 0 || f.active < f.options.MaxConcurrent) {
		call := f.queue[0]
		f.queue = f.queue[1:]
		if call.finished {
			continue
		}
		f.startCallLocked(call, dels)
	}
}

func (f *Forwarder) deliverAll(dels []delivery) {
	for _, d := range dels {
		for _, w := range d.waiters {
			var response []byte
			if d.response == nil {
				response = servfail(w.query)
			} else if w.cacheable {
				response = answerFrom(d.response, w.question, w.id)
			} else {
				response = withID(d.response, w.id)
			}
			if len(response) > 0 && w.reply != nil {
				w.reply(response)
			}
		}
	}
}

// serveUDP reads queries from one listener and hands them to dispatch. The
// reader never waits on an upstream: the answer is written later from the
// completion path, so a slow resolver cannot stop this loop from draining the
// socket.
func (f *Forwarder) serveUDP(conn *net.UDPConn) {
	buf := make([]byte, 65535)
	for {
		n, client, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 12 {
			continue
		}
		query := append([]byte(nil), buf[:n]...)
		addr := *client
		f.dispatch(query, func(response []byte) {
			_, _ = conn.WriteToUDP(response, &addr)
		})
	}
}

// answerFrom hands one caller the answer that was produced for another: its own
// id, its own question as it was typed. An answer that cannot be rebuilt is
// still worth sending with the right id - the records are the same.
func answerFrom(response []byte, question dnsmessage.Question, id uint16) []byte {
	var message dnsmessage.Message
	if err := message.Unpack(response); err != nil {
		return withID(response, id)
	}
	message.Header.ID = id
	message.Questions = []dnsmessage.Question{question}
	packed, err := message.Pack()
	if err != nil {
		return withID(response, id)
	}

	return packed
}

// withID replaces the first two bytes of a DNS message, which is its id.
func withID(response []byte, id uint16) []byte {
	out := append([]byte(nil), response...)
	if len(out) >= 2 {
		binary.BigEndian.PutUint16(out[:2], id)
	}

	return out
}

func (f *Forwarder) refreshUpstreams() {
	servers := Nameservers(f.options.ResolvConf)
	// A system resolver that points back at one of the tunnel addresses would
	// make this forwarder ask itself. That is not a configuration to answer,
	// it is one to skip.
	listening := make(map[string]bool, len(f.addresses))
	for _, address := range f.ListenAddresses() {
		listening[address] = true
	}
	// Start reads resolv.conf before it binds, so the listener addresses do
	// not exist yet. The production port is fixed, which is enough to catch
	// the loop even then; the ephemeral ports tests use are deliberately not
	// treated as a match.
	if len(listening) == 0 && f.listenPort() != 0 && f.listenPort() == f.upstreamPort() {
		for _, address := range f.addresses {
			if addr, err := netip.ParseAddr(strings.TrimSpace(address)); err == nil {
				listening[net.JoinHostPort(addr.String(), strconv.Itoa(f.listenPort()))] = true
			}
		}
	}
	port := strconv.Itoa(f.upstreamPort())
	kept := servers[:0]
	for _, server := range servers {
		if !listening[net.JoinHostPort(server, port)] {
			kept = append(kept, server)
		}
	}
	f.mu.Lock()
	f.upstreams = append([]string(nil), kept...)
	f.mu.Unlock()
}

func (f *Forwarder) serveTCP(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		f.tcpConns.Store(conn, struct{}{})
		go f.handleTCPConn(conn)
	}
}

// handleTCPConn serves one connection for as long as the client keeps it.
// The reader and writer are separate: dispatch completion only enqueues an
// answer into a bounded per-connection queue, so a slow client can never block
// an upstream reader or another client. When the client stops reading, the
// number of outstanding queries hits maxTCPInFlight and this loop stops
// reading more queries - TCP backpressure through the kernel receive window,
// not a closed connection and not an unbounded in-process queue.
func (f *Forwarder) handleTCPConn(conn net.Conn) {
	idle := tcpIdleTimeout
	if f.options.Timeout > idle {
		idle = f.options.Timeout
	}

	connDone := make(chan struct{})
	writerDone := make(chan struct{})
	outbound := make(chan []byte, maxTCPInFlight)
	inFlight := make(chan struct{}, maxTCPInFlight)

	go func() {
		defer close(writerDone)
		defer func() { _ = conn.Close() }()
		for {
			select {
			case <-connDone:
				return
			case response := <-outbound:
				_ = conn.SetWriteDeadline(time.Now().Add(idle))
				if err := writeMessage(conn, response); err != nil {
					return
				}
				<-inFlight
			}
		}
	}()

	defer func() {
		close(connDone)
		_ = conn.Close()
		f.tcpConns.Delete(conn)
	}()

	reply := func(response []byte) {
		select {
		case <-writerDone:
			return
		default:
		}
		select {
		case outbound <- response:
		case <-writerDone:
		default:
			// The token bound means the queue has room for every dispatched
			// query; reaching this default would mean the writer is gone.
		}
	}

	for {
		select {
		case inFlight <- struct{}{}:
		case <-writerDone:
			return
		}

		_ = conn.SetReadDeadline(time.Now().Add(idle))
		query, err := readMessage(conn)
		if err != nil {
			<-inFlight
			return
		}
		if len(query) < 12 {
			<-inFlight
			return
		}
		f.dispatch(query, reply)
	}
}

// exchangeTCP asks the upstream resolvers over TCP, which is what a client
// that saw a truncated UDP answer retries with.
func exchangeTCP(upstream string, port int, query []byte, timeout time.Duration) ([]byte, error) {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(upstream, strconv.Itoa(port)), timeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(timeout))
	if err := writeMessage(conn, query); err != nil {
		return nil, err
	}
	response, err := readMessage(conn)
	if err != nil {
		return nil, err
	}
	if len(response) < 2 || binary.BigEndian.Uint16(response[:2]) != binary.BigEndian.Uint16(query[:2]) {
		return nil, errors.New("upstream answered a different query")
	}
	return response, nil
}

func readMessage(conn net.Conn) ([]byte, error) {
	var length [2]byte
	if _, err := io.ReadFull(conn, length[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(length[:]))
	if n == 0 {
		return nil, errors.New("empty DNS message")
	}
	message := make([]byte, n)
	if _, err := io.ReadFull(conn, message); err != nil {
		return nil, err
	}
	return message, nil
}

func writeMessage(conn net.Conn, message []byte) error {
	if len(message) > 65535 {
		return errors.New("DNS message is too large")
	}
	buf := make([]byte, 2+len(message))
	binary.BigEndian.PutUint16(buf[:2], uint16(len(message)))
	copy(buf[2:], message)
	_, err := conn.Write(buf)
	return err
}

// servfail answers a query the upstreams could not, so a client gets a quick
// "try again later" instead of waiting out its own timeout.
func servfail(query []byte) []byte {
	var parser dnsmessage.Parser
	header, err := parser.Start(query)
	if err != nil {
		return nil
	}
	question, err := parser.Question()
	if err != nil {
		return nil
	}

	builder := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID:                 header.ID,
		Response:           true,
		OpCode:             header.OpCode,
		RecursionDesired:   header.RecursionDesired,
		RecursionAvailable: true,
		RCode:              dnsmessage.RCodeServerFailure,
	})
	builder.EnableCompression()
	if err := builder.StartQuestions(); err != nil {
		return nil
	}
	if err := builder.Question(question); err != nil {
		return nil
	}
	message, err := builder.Finish()
	if err != nil {
		return nil
	}
	return message
}
