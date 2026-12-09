// Package dnsproxy answers DNS queries on the tunnel addresses of a server
// and forwards them to the resolver the container itself uses.
//
// The point is the same as Docker's embedded resolver: a client should not
// have to be given a public DNS address that may or may not be reachable from
// the network the panel happens to run in. The server already has a working
// resolver in /etc/resolv.conf; this package gives the clients a way to use it
// without exposing a resolver on the host's public interface.
package dnsproxy

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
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
	defaultResolvConf    = "/etc/resolv.conf"
	defaultTimeout       = 5 * time.Second
	defaultRefresh       = 30 * time.Second
	defaultMaxConcurrent = 4096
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

	// Timeout bounds one query to one upstream.
	Timeout time.Duration

	// Refresh is how often ResolvConf is read again.
	Refresh time.Duration

	// MaxConcurrent bounds how many queries the forwarder works on at once.
	// 0 means defaultMaxConcurrent. Beyond it a query is dropped rather than
	// queued: the client retries, and dropping keeps a flood from growing an
	// unbounded pile of goroutines. The ceiling is also a memory ceiling -
	// every query in flight holds a goroutine and a 64 KiB answer buffer, so
	// 4096 of them answering nothing would be about 290 MiB. Ordinary load
	// never comes near it: a query is done in milliseconds, and identical
	// questions share one exchange.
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
	// inflight holds the questions being asked upstream right now, so a
	// burst of identical queries becomes one round trip.
	inflightMu sync.Mutex
	inflight   map[cacheKey]*inflightQuery

	closeOnce sync.Once
	done      chan struct{}
	sem       chan struct{}
}

// inflightQuery is one upstream exchange other callers can wait for. The
// response and err are written before done is closed, which is what makes
// reading them after <-done safe.
type inflightQuery struct {
	done     chan struct{}
	response []byte
	err      error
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
	if options.MaxConcurrent <= 0 {
		options.MaxConcurrent = defaultMaxConcurrent
	}

	f := &Forwarder{
		addresses: append([]string(nil), addresses...),
		options:   options,
		done:      make(chan struct{}),
		sem:       make(chan struct{}, options.MaxConcurrent),
		inflight:  map[cacheKey]*inflightQuery{},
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

		udpConn, err := net.ListenUDP(network, &net.UDPAddr{IP: net.IP(addr.AsSlice()), Port: port})
		if err != nil {
			errs = append(errs, fmt.Errorf("udp %s: %w", address, err))
		} else {
			if port == 0 {
				// The UDP socket picked the ephemeral port; TCP has to
				// answer on the same one for a client that retries over
				// TCP after a truncated answer.
				port = udpConn.LocalAddr().(*net.UDPAddr).Port
			}
			f.mu.Lock()
			f.udp = append(f.udp, udpConn)
			f.mu.Unlock()
			go f.serveUDP(udpConn)
		}

		tcpListener, err := net.ListenTCP(tcpNetwork, &net.TCPAddr{IP: net.IP(addr.AsSlice()), Port: port})
		if err != nil {
			errs = append(errs, fmt.Errorf("tcp %s: %w", address, err))
		} else {
			f.mu.Lock()
			f.tcp = append(f.tcp, tcpListener)
			f.mu.Unlock()
			go f.serveTCP(tcpListener)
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

	go f.refreshLoop()
	return startErr
}

// Stop closes every listener and connection. Queries already in flight finish
// or time out on their own; nothing waits on them, so stopping a server is not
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
	})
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

		select {
		case f.sem <- struct{}{}:
			go func() {
				defer func() { <-f.sem }()
				f.answerUDP(conn, client, query)
			}()
		default:
			// More queries are outstanding than this box should carry.
			// Dropping one lets the client retry instead of growing an
			// unbounded pile of goroutines.
		}
	}
}

func (f *Forwarder) answerUDP(conn *net.UDPConn, client *net.UDPAddr, query []byte) {
	response, err := f.exchangeUDP(query)
	if err != nil {
		response = servfail(query)
	}
	if len(response) > 0 {
		_, _ = conn.WriteToUDP(response, client)
	}
}

// exchangeUDP answers a query over UDP: from the cache, from the exchange
// already in flight for the same question, or from the upstreams.
func (f *Forwarder) exchangeUDP(query []byte) ([]byte, error) {
	return f.exchange(query, f.forwardUDP)
}

// exchangeTCP is the same for a client that retried over TCP.
func (f *Forwarder) exchangeTCP(query []byte) ([]byte, error) {
	return f.exchange(query, f.forwardTCP)
}

// exchange is the one place the cache and the in-flight set are consulted, so
// UDP and TCP share both: a question answered over one is answered for the
// other as well.
func (f *Forwarder) exchange(query []byte, forward func([]byte) ([]byte, error)) ([]byte, error) {
	key, question, id, cacheable := cacheKeyFor(query)
	if f.cache == nil || !cacheable {
		return forward(query)
	}
	if response, hit := f.cache.get(key, question, id); hit {
		return response, nil
	}

	return f.coalesce(key, question, id, query, forward)
}

// coalesce asks upstream once for a question that several clients are waiting
// on. The first caller does the work and publishes the answer; the rest wait
// for it and take a copy with their own id and question, which is what keeps a
// page load - twenty names, each asked for by two stacks - from becoming forty
// round trips.
func (f *Forwarder) coalesce(key cacheKey, question dnsmessage.Question, id uint16, query []byte, forward func([]byte) ([]byte, error)) ([]byte, error) {
	f.inflightMu.Lock()
	if call, waiting := f.inflight[key]; waiting {
		f.inflightMu.Unlock()
		<-call.done
		if call.err != nil {
			return nil, call.err
		}
		if response, hit := f.cache.get(key, question, id); hit {
			return response, nil
		}
		return answerFrom(call.response, question, id)
	}
	call := &inflightQuery{done: make(chan struct{})}
	f.inflight[key] = call
	f.inflightMu.Unlock()

	call.response, call.err = forward(query)
	if call.err == nil {
		f.cache.put(key, call.response)
	}

	f.inflightMu.Lock()
	delete(f.inflight, key)
	f.inflightMu.Unlock()
	close(call.done)

	if call.err != nil {
		return nil, call.err
	}
	if response, hit := f.cache.get(key, question, id); hit {
		return response, nil
	}
	return answerFrom(call.response, question, id)
}

// answerFrom hands one caller the answer that was produced for another: its own
// id, its own question as it was typed. An answer that cannot be rebuilt is
// still worth sending with the right id - the records are the same.
func answerFrom(response []byte, question dnsmessage.Question, id uint16) ([]byte, error) {
	var message dnsmessage.Message
	if err := message.Unpack(response); err != nil {
		return withID(response, id), nil
	}
	message.Header.ID = id
	message.Questions = []dnsmessage.Question{question}
	packed, err := message.Pack()
	if err != nil {
		return withID(response, id), nil
	}

	return packed, nil
}

// withID replaces the first two bytes of a DNS message, which is its id.
func withID(response []byte, id uint16) []byte {
	out := append([]byte(nil), response...)
	if len(out) >= 2 {
		binary.BigEndian.PutUint16(out[:2], id)
	}

	return out
}

// forwardUDP asks the upstream resolvers in turn.
func (f *Forwarder) forwardUDP(query []byte) ([]byte, error) {
	var lastErr error
	for _, upstream := range f.Upstreams() {
		response, err := exchangeUDP(upstream, f.upstreamPort(), query, f.options.Timeout)
		if err == nil {
			return response, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no upstream resolver is configured")
	}
	return nil, lastErr
}

func exchangeUDP(upstream string, port int, query []byte, timeout time.Duration) ([]byte, error) {
	address, err := net.ResolveUDPAddr("udp", net.JoinHostPort(upstream, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	conn, err := net.DialUDP("udp", nil, address)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}

	// The buffer stays off the heap: net.UDPConn.Read does not keep it, so the
	// compiler keeps the 64 KiB in this frame instead of handing the garbage
	// collector a fresh one per query. A sync.Pool here would put it back on
	// the heap and buy nothing.
	buf := make([]byte, 65535)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return nil, err
		}
		// A connected UDP socket already filters by source; the id check
		// keeps a stale answer to an earlier query on the same socket from
		// being handed to the wrong client.
		if n >= 2 && binary.BigEndian.Uint16(buf[:2]) == binary.BigEndian.Uint16(query[:2]) {
			return append([]byte(nil), buf[:n]...), nil
		}
	}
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
		go func() {
			defer f.tcpConns.Delete(conn)
			defer conn.Close()
			f.answerTCP(conn)
		}()
	}
}

func (f *Forwarder) answerTCP(conn net.Conn) {
	for {
		_ = conn.SetDeadline(time.Now().Add(f.options.Timeout))
		query, err := readMessage(conn)
		if err != nil {
			return
		}
		if len(query) < 12 {
			return
		}

		response, err := f.exchangeTCP(query)
		if err != nil {
			response = servfail(query)
		}
		if len(response) == 0 {
			return
		}
		if err := writeMessage(conn, response); err != nil {
			return
		}
	}
}

// forwardTCP asks the upstream resolvers over TCP, which is what a client that
// saw a truncated UDP answer retries with.
func (f *Forwarder) forwardTCP(query []byte) ([]byte, error) {
	var lastErr error
	for _, upstream := range f.Upstreams() {
		response, err := exchangeTCP(upstream, f.upstreamPort(), query, f.options.Timeout)
		if err == nil {
			return response, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no upstream resolver is configured")
	}
	return nil, lastErr
}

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
