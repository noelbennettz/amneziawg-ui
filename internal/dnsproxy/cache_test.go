package dnsproxy

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// countingUpstream is a resolver that remembers how many questions reached it,
// which is the only way to tell a cache from a fast upstream.
type countingUpstream struct {
	port    int
	queries atomic.Int64
	answer  func(query []byte) []byte
	// delay is how long the fake resolver takes; set before any query and
	// read by the answer goroutines, so it is atomic.
	delay atomic.Int64
}

func startCountingUpstream(t *testing.T, answer func(query []byte) []byte) *countingUpstream {
	t.Helper()

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	upstream := &countingUpstream{
		port:   conn.LocalAddr().(*net.UDPAddr).Port,
		answer: answer,
	}
	go func() {
		buf := make([]byte, 65535)
		for {
			n, client, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			query := append([]byte(nil), buf[:n]...)
			upstream.queries.Add(1)
			go func() {
				if delay := time.Duration(upstream.delay.Load()); delay > 0 {
					time.Sleep(delay)
				}
				if response := upstream.answer(query); response != nil {
					_, _ = conn.WriteToUDP(response, client)
				}
			}()
		}
	}()

	return upstream
}

// newCachedForwarder starts a forwarder against upstream, with a clock the test
// can move: the returned offset is added to the moment the forwarder started.
// It is atomic because the forwarder reads it from its own goroutines.
func newCachedForwarder(t *testing.T, upstream *countingUpstream) (*Forwarder, *atomic.Int64) {
	t.Helper()

	conf := writeResolvConf(t, "nameserver 127.0.0.1\n")
	forwarder := New([]string{"127.0.0.1"}, Options{
		Port:         -1,
		UpstreamPort: upstream.port,
		ResolvConf:   conf,
		Timeout:      time.Second,
	})
	started := time.Now()
	var offset atomic.Int64
	forwarder.cache.now = func() time.Time { return started.Add(time.Duration(offset.Load())) }

	if err := forwarder.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(forwarder.Stop)

	return forwarder, &offset
}

// answerWithA answers every question with one A record carrying ttl.
func answerWithA(query []byte, ttl uint32) []byte {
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
		RecursionDesired:   header.RecursionDesired,
		RecursionAvailable: true,
	})
	builder.EnableCompression()
	if err := builder.StartQuestions(); err != nil {
		return nil
	}
	if err := builder.Question(question); err != nil {
		return nil
	}
	if err := builder.StartAnswers(); err != nil {
		return nil
	}
	if err := builder.AResource(dnsmessage.ResourceHeader{
		Name:  question.Name,
		Type:  dnsmessage.TypeA,
		Class: dnsmessage.ClassINET,
		TTL:   ttl,
	}, dnsmessage.AResource{A: [4]byte{192, 0, 2, 1}}); err != nil {
		return nil
	}
	message, err := builder.Finish()
	if err != nil {
		return nil
	}

	return message
}

// answerNoSuchName answers with NXDOMAIN and an SOA whose minimum TTL is what
// a resolver is allowed to cache the emptiness for.
func answerNoSuchName(query []byte, soaTTL, minimum uint32) []byte {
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
		RecursionDesired:   header.RecursionDesired,
		RecursionAvailable: true,
		RCode:              dnsmessage.RCodeNameError,
	})
	if err := builder.StartQuestions(); err != nil {
		return nil
	}
	if err := builder.Question(question); err != nil {
		return nil
	}
	if err := builder.StartAuthorities(); err != nil {
		return nil
	}
	if err := builder.SOAResource(dnsmessage.ResourceHeader{
		Name:  dnsmessage.MustNewName("example.com."),
		Type:  dnsmessage.TypeSOA,
		Class: dnsmessage.ClassINET,
		TTL:   soaTTL,
	}, dnsmessage.SOAResource{
		NS:     dnsmessage.MustNewName("ns.example.com."),
		MBox:   dnsmessage.MustNewName("hostmaster.example.com."),
		Serial: 1, Refresh: 60, Retry: 60, Expire: 60, MinTTL: minimum,
	}); err != nil {
		return nil
	}
	message, err := builder.Finish()
	if err != nil {
		return nil
	}

	return message
}

// answerTTLOf reads the TTL of the first answer record.
func answerTTLOf(t *testing.T, response []byte) uint32 {
	t.Helper()

	var message dnsmessage.Message
	if err := message.Unpack(response); err != nil {
		t.Fatalf("unpack: %v", err)
	}
	if len(message.Answers) == 0 {
		t.Fatalf("response has no answers: %v", message)
	}

	return message.Answers[0].Header.TTL
}

func questionOf(t *testing.T, response []byte) dnsmessage.Question {
	t.Helper()

	var parser dnsmessage.Parser
	if _, err := parser.Start(response); err != nil {
		t.Fatalf("parse: %v", err)
	}
	question, err := parser.Question()
	if err != nil {
		t.Fatalf("parse question: %v", err)
	}

	return question
}

func testQueryNamed(t *testing.T, id uint16, name string) []byte {
	t.Helper()

	builder := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: id, RecursionDesired: true})
	if err := builder.StartQuestions(); err != nil {
		t.Fatal(err)
	}
	if err := builder.Question(dnsmessage.Question{
		Name:  dnsmessage.MustNewName(name),
		Type:  dnsmessage.TypeA,
		Class: dnsmessage.ClassINET,
	}); err != nil {
		t.Fatal(err)
	}
	message, err := builder.Finish()
	if err != nil {
		t.Fatal(err)
	}

	return message
}

// A question asked twice is asked upstream once, and each client gets its own
// id back: that is the whole point of the cache.
func TestForwarderAnswersARepeatedQuestionFromTheCache(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte { return answerWithA(query, 300) })
	forwarder, _ := newCachedForwarder(t, upstream)
	address := forwarder.ListenAddresses()[0]

	checkAnswer(t, askUDP(t, address, testQuery(t, 0x1111)), 0x1111)
	checkAnswer(t, askUDP(t, address, testQuery(t, 0x2222)), 0x2222)
	// The TCP side shares the cache: a client that retries over TCP after a
	// truncated answer must not cost a second round trip for a known name.
	checkAnswer(t, askTCP(t, address, testQuery(t, 0x3333)), 0x3333)

	if got := upstream.queries.Load(); got != 1 {
		t.Errorf("upstream saw %d queries, want 1: the others were in the cache", got)
	}
}

// A cached record's lifetime counts down while it waits: a client must never be
// handed a TTL longer than the one the authority granted.
func TestCacheCountsTheTTLDown(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte { return answerWithA(query, 300) })
	forwarder, now := newCachedForwarder(t, upstream)
	address := forwarder.ListenAddresses()[0]

	first := askUDP(t, address, testQuery(t, 1))
	if ttl := answerTTLOf(t, first); ttl != 300 {
		t.Fatalf("fresh answer has TTL %d, want 300", ttl)
	}

	now.Add(int64(100 * time.Second))
	second := askUDP(t, address, testQuery(t, 2))

	if ttl := answerTTLOf(t, second); ttl != 200 {
		t.Errorf("answer 100s later has TTL %d, want 200", ttl)
	}
	if got := upstream.queries.Load(); got != 1 {
		t.Errorf("upstream saw %d queries, want 1", got)
	}
}

// By default an entry expires at its TTL: the next question asks upstream
// again instead of receiving stale data.
func TestCacheExpiresAtTTLAndRefetches(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte { return answerWithA(query, 60) })
	forwarder, now := newCachedForwarder(t, upstream)
	address := forwarder.ListenAddresses()[0]

	askUDP(t, address, testQuery(t, 1))
	now.Add(int64(61 * time.Second))
	response := askUDP(t, address, testQuery(t, 2))
	if ttl := answerTTLOf(t, response); ttl != 60 {
		t.Errorf("answer after TTL has TTL %d, want 60 from a fresh upstream query", ttl)
	}
	if got := upstream.queries.Load(); got != 2 {
		t.Errorf("upstream saw %d queries, want 2: the expired entry was not served stale", got)
	}
}

// A positive StaleWindow opts into serving the expired answer briefly while a
// background refresh runs; the next question gets the renewed answer.
func TestCacheServesStaleOnlyWhenEnabled(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte { return answerWithA(query, 60) })
	conf := writeResolvConf(t, "nameserver 127.0.0.1\n")
	forwarder := New([]string{"127.0.0.1"}, Options{
		Port:         -1,
		UpstreamPort: upstream.port,
		ResolvConf:   conf,
		Timeout:      time.Second,
		StaleWindow:  5 * time.Minute,
	})
	started := time.Now()
	var offset atomic.Int64
	forwarder.cache.now = func() time.Time { return started.Add(time.Duration(offset.Load())) }
	if err := forwarder.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer forwarder.Stop()
	address := forwarder.ListenAddresses()[0]

	askUDP(t, address, testQuery(t, 1))
	offset.Add(int64(61 * time.Second))
	stale := askUDP(t, address, testQuery(t, 2))
	if ttl := answerTTLOf(t, stale); ttl != 1 {
		t.Errorf("stale answer has TTL %d, want 1", ttl)
	}

	deadline := time.Now().Add(time.Second)
	for upstream.queries.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := upstream.queries.Load(); got != 2 {
		t.Fatalf("upstream saw %d queries, want 2 after the stale refresh", got)
	}

	var refreshedTTL uint32
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		refreshed := askUDP(t, address, testQuery(t, 3))
		refreshedTTL = answerTTLOf(t, refreshed)
		if refreshedTTL == 60 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if refreshedTTL != 60 {
		t.Errorf("refreshed answer has TTL %d, want 60", refreshedTTL)
	}
	if got := upstream.queries.Load(); got != 2 {
		t.Errorf("upstream saw %d queries, want 2: the refreshed answer was cached", got)
	}
}

// A fresh hit near the end of the entry's lifetime still answers from cache
// and starts a background refresh, so the next question gets a renewed TTL
// before the entry expires.
func TestCacheRefreshesAheadOfExpiry(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte { return answerWithA(query, 10) })
	forwarder, now := newCachedForwarder(t, upstream)
	address := forwarder.ListenAddresses()[0]

	first := askUDP(t, address, testQuery(t, 1))
	if ttl := answerTTLOf(t, first); ttl != 10 {
		t.Fatalf("first answer TTL %d, want 10", ttl)
	}
	now.Add(int64(9500 * time.Millisecond))
	second := askUDP(t, address, testQuery(t, 2))
	if ttl := answerTTLOf(t, second); ttl == 0 {
		t.Fatalf("answer at 9.5s has TTL 0")
	}

	deadline := time.Now().Add(time.Second)
	for upstream.queries.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := upstream.queries.Load(); got != 2 {
		t.Fatalf("upstream saw %d queries, want 2 after refresh-ahead", got)
	}

	var refreshedTTL uint32
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		refreshed := askUDP(t, address, testQuery(t, 3))
		refreshedTTL = answerTTLOf(t, refreshed)
		if refreshedTTL == 10 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if refreshedTTL != 10 {
		t.Errorf("refreshed answer has TTL %d, want 10", refreshedTTL)
	}
	if got := upstream.queries.Load(); got != 2 {
		t.Errorf("upstream saw %d queries, want 2: prefetch renewed the entry", got)
	}
}

// "This name has nothing" is cached too, for the lifetime the SOA grants it -
// and not for the SOA's own TTL when that is longer.
func TestCacheKeepsANegativeAnswerForTheSOAMinimum(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte { return answerNoSuchName(query, 3600, 60) })
	forwarder, now := newCachedForwarder(t, upstream)
	address := forwarder.ListenAddresses()[0]

	askUDP(t, address, testQuery(t, 1))
	askUDP(t, address, testQuery(t, 2))
	if got := upstream.queries.Load(); got != 1 {
		t.Fatalf("upstream saw %d queries, want 1", got)
	}

	now.Add(int64(61 * time.Second))
	askUDP(t, address, testQuery(t, 3))
	deadline := time.Now().Add(time.Second)
	for upstream.queries.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := upstream.queries.Load(); got != 2 {
		t.Errorf("upstream saw %d queries after the SOA minimum passed, want 2", got)
	}
}

// A failure is not an answer: SERVFAIL is asked again next time.
func TestCacheKeepsNoFailure(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte {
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
			ID:               header.ID,
			Response:         true,
			RecursionDesired: header.RecursionDesired,
			RCode:            dnsmessage.RCodeServerFailure,
		})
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
	})
	forwarder, _ := newCachedForwarder(t, upstream)
	address := forwarder.ListenAddresses()[0]

	askUDP(t, address, testQuery(t, 1))
	askUDP(t, address, testQuery(t, 2))

	if got := upstream.queries.Load(); got != 2 {
		t.Errorf("upstream saw %d queries, want 2: a SERVFAIL must not be cached", got)
	}
}

// The cached answer is rebuilt around the question the client actually sent, so
// a client that mixed the case of the name - the 0x20 trick against spoofing -
// still recognises its own answer.
func TestCacheAnswersTheQuestionTheClientAsked(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte { return answerWithA(query, 300) })
	forwarder, _ := newCachedForwarder(t, upstream)
	address := forwarder.ListenAddresses()[0]

	askUDP(t, address, testQueryNamed(t, 1, "EXAMPLE.com."))
	second := askUDP(t, address, testQueryNamed(t, 2, "example.COM."))

	if got := questionOf(t, second).Name.String(); got != "example.COM." {
		t.Errorf("the answer carries the question %q, want the one that was asked", got)
	}
	if got := upstream.queries.Load(); got != 1 {
		t.Errorf("upstream saw %d queries, want 1", got)
	}
}

// A burst of the same question is one upstream exchange, not one per client.
func TestConcurrentIdenticalQueriesAskUpstreamOnce(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte { return answerWithA(query, 300) })
	upstream.delay.Store(int64(100 * time.Millisecond))
	forwarder, _ := newCachedForwarder(t, upstream)
	address := forwarder.ListenAddresses()[0]

	const clients = 40
	var wg sync.WaitGroup
	errs := make(chan error, clients)
	for i := 1; i <= clients; i++ {
		wg.Add(1)
		go func(id uint16) {
			defer wg.Done()
			response, err := queryUDP(address, testQuery(t, id))
			if err != nil {
				errs <- err
				return
			}
			if err := checkResponse(response, id); err != nil {
				errs <- err
			}
		}(uint16(i))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	if got := upstream.queries.Load(); got != 1 {
		t.Errorf("upstream saw %d queries for %d identical ones, want 1", got, clients)
	}
}

// The cache is a cache: a deployment that does not want one asks for none.
func TestCacheCanBeTurnedOff(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte { return answerWithA(query, 300) })
	conf := writeResolvConf(t, "nameserver 127.0.0.1\n")

	forwarder := New([]string{"127.0.0.1"}, Options{
		Port:         -1,
		UpstreamPort: upstream.port,
		ResolvConf:   conf,
		Timeout:      time.Second,
		CacheSize:    -1,
	})
	if err := forwarder.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer forwarder.Stop()

	address := forwarder.ListenAddresses()[0]
	askUDP(t, address, testQuery(t, 1))
	askUDP(t, address, testQuery(t, 2))

	if got := upstream.queries.Load(); got != 2 {
		t.Errorf("upstream saw %d queries, want 2 with the cache off", got)
	}
}

// Entries are swept once their TTL and stale window have passed even when
// nobody asks for that name again, so a high capacity does not retain dead
// entries indefinitely.
func TestCacheSweepsEntriesPastStaleWindow(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte { return answerWithA(query, 60) })
	forwarder, now := newCachedForwarder(t, upstream)
	address := forwarder.ListenAddresses()[0]

	askUDP(t, address, testQuery(t, 1))
	now.Add(int64(61*time.Second + 5*time.Minute + time.Minute))
	askUDP(t, address, testQueryNamed(t, 2, "other.example.com."))

	forwarder.cache.mu.Lock()
	got := len(forwarder.cache.entries)
	forwarder.cache.mu.Unlock()
	if got != 1 {
		t.Errorf("cache holds %d entries after the sweep, want 1 (the expired one removed)", got)
	}
}

func TestDefaultCacheCapacityIsLargeWithTTLSweep(t *testing.T) {
	f := New([]string{"127.0.0.1"}, Options{})
	if f.cache == nil || f.cache.size != defaultCacheSize || defaultCacheSize < 8192 {
		t.Errorf("default cache = %+v (size %d), want the high-capacity TTL cache", f.cache, defaultCacheSize)
	}
}

func TestCacheByteBudgetEvictsAndSkipsOversizedAnswers(t *testing.T) {
	base := time.Now()
	c := newAnswerCache(100)
	c.now = func() time.Time { return base }

	putA := func(name string) {
		query := testQueryNamed(t, 1, name)
		key, _, _, _ := cacheKeyFor(query)
		c.put(key, answerWithA(query, 300), 5*time.Minute)
	}

	// Two typical entries fit under a deliberately small byte budget; the
	// third pushes the oldest out.
	c.maxBytes = 2 * (int64(len(answerWithA(testQueryNamed(t, 1, "x.example.com."), 300))) + entryOverhead)
	putA("a.example.com.")
	putA("b.example.com.")
	if len(c.entries) != 2 || c.bytes > c.maxBytes {
		t.Fatalf("after two entries: %d entries, %d bytes (max %d)", len(c.entries), c.bytes, c.maxBytes)
	}
	putA("c.example.com.")
	if len(c.entries) != 2 || c.bytes > c.maxBytes {
		t.Errorf("after third entry: %d entries, %d bytes (max %d), want oldest evicted", len(c.entries), c.bytes, c.maxBytes)
	}
	if _, ok := c.entries[cacheKey{name: "a.example.com.", qtype: dnsmessage.TypeA, qclass: dnsmessage.ClassINET}]; ok {
		t.Error("oldest entry was not evicted under the byte budget")
	}

	// A single answer larger than the whole budget is not cached at all.
	c.maxBytes = 10
	putA("huge.example.com.")
	if len(c.entries) != 2 {
		t.Errorf("oversized answer changed the cache: %d entries", len(c.entries))
	}
}
