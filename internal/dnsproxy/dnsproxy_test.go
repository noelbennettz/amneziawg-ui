package dnsproxy

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestNameserversReadsBothStacksAndDropsTheUnspecifiedAddress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resolv.conf")
	content := strings.Join([]string{
		"# a comment",
		"nameserver 127.0.0.11",
		"nameserver 2606:4700:4700::1111 # trailing comment",
		"nameserver 127.0.0.11",
		"nameserver 0.0.0.0",
		"search example.com",
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	got := Nameservers(path)
	want := []string{"127.0.0.11", "2606:4700:4700::1111"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("Nameservers = %q, want %q", got, want)
	}
}

func TestForwarderAnswersUDPAndTCP(t *testing.T) {
	upstreamPort := startFakeUpstream(t)
	conf := writeResolvConf(t, "nameserver 127.0.0.1\n")

	forwarder := New([]string{"127.0.0.1"}, Options{
		Port:         -1,
		UpstreamPort: upstreamPort,
		ResolvConf:   conf,
		Timeout:      500 * time.Millisecond,
	})
	if err := forwarder.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer forwarder.Stop()

	addresses := forwarder.ListenAddresses()
	if len(addresses) == 0 {
		t.Fatal("no listener address")
	}
	address := addresses[0]

	query := testQuery(t, 0x1234)
	udpResponse := askUDP(t, address, query)
	checkAnswer(t, udpResponse, 0x1234)

	tcpResponse := askTCP(t, address, query)
	checkAnswer(t, tcpResponse, 0x1234)
}

func TestForwarderReturnsServfailWithoutAnUpstream(t *testing.T) {
	conf := writeResolvConf(t, "")

	forwarder := New([]string{"127.0.0.1"}, Options{
		Port:       -1,
		ResolvConf: conf,
		Timeout:    100 * time.Millisecond,
	})
	if err := forwarder.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer forwarder.Stop()

	response := askUDP(t, forwarder.ListenAddresses()[0], testQuery(t, 0x4321))
	var parser dnsmessage.Parser
	header, err := parser.Start(response)
	if err != nil {
		t.Fatalf("parse response: %v", err)
	}
	if header.ID != 0x4321 || !header.Response || header.RCode != dnsmessage.RCodeServerFailure {
		t.Fatalf("header = %+v, want a SERVFAIL response with id 0x4321", header)
	}
}

func TestForwarderFallsBackToTheSecondUpstream(t *testing.T) {
	upstreamPort := startFakeUpstream(t)
	// The first address is TEST-NET-1: sending to it succeeds far enough to
	// arm the timeout, and nothing answers.
	conf := writeResolvConf(t, "nameserver 192.0.2.1\nnameserver 127.0.0.1\n")

	forwarder := New([]string{"127.0.0.1"}, Options{
		Port:         -1,
		UpstreamPort: upstreamPort,
		ResolvConf:   conf,
		Timeout:      100 * time.Millisecond,
	})
	if err := forwarder.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer forwarder.Stop()

	response := askUDP(t, forwarder.ListenAddresses()[0], testQuery(t, 0xabcd))
	checkAnswer(t, response, 0xabcd)
}

func TestForwarderHandlesConcurrentQueries(t *testing.T) {
	upstreamPort := startFakeUpstream(t)
	conf := writeResolvConf(t, "nameserver 127.0.0.1\n")

	forwarder := New([]string{"127.0.0.1"}, Options{
		Port:         -1,
		UpstreamPort: upstreamPort,
		ResolvConf:   conf,
		Timeout:      time.Second,
	})
	if err := forwarder.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer forwarder.Stop()

	address := forwarder.ListenAddresses()[0]
	const udpQueries, tcpQueries = 200, 50
	total := udpQueries + tcpQueries
	queries := make([][]byte, total)
	for i := range queries {
		queries[i] = testQuery(t, uint16(i+1))
	}
	errs := make(chan error, total)
	var wg sync.WaitGroup

	for i := 0; i < udpQueries; i++ {
		wg.Add(1)
		go func(id uint16, query []byte) {
			defer wg.Done()
			response, err := queryUDP(address, query)
			if err != nil {
				errs <- fmt.Errorf("udp id %d: %w", id, err)
				return
			}
			if err := checkResponse(response, id); err != nil {
				errs <- fmt.Errorf("udp id %d: %w", id, err)
			}
		}(uint16(i+1), queries[i])
	}
	for i := 0; i < tcpQueries; i++ {
		wg.Add(1)
		index := udpQueries + i
		go func(id uint16, query []byte) {
			defer wg.Done()
			response, err := queryTCP(address, query)
			if err != nil {
				errs <- fmt.Errorf("tcp id %d: %w", id, err)
				return
			}
			if err := checkResponse(response, id); err != nil {
				errs <- fmt.Errorf("tcp id %d: %w", id, err)
			}
		}(uint16(index+1), queries[index])
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// A TCP client keeps its connection across queries: the server does not close
// it after one answer, so a resolver client can pipeline or reuse it.
func TestForwarderKeepsTCPConnectionOpenForMoreQueries(t *testing.T) {
	upstreamPort := startFakeUpstream(t)
	conf := writeResolvConf(t, "nameserver 127.0.0.1\n")

	forwarder := New([]string{"127.0.0.1"}, Options{
		Port:         -1,
		UpstreamPort: upstreamPort,
		ResolvConf:   conf,
		Timeout:      time.Second,
	})
	if err := forwarder.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer forwarder.Stop()

	conn, err := net.Dial("tcp", forwarder.ListenAddresses()[0])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	for _, id := range []uint16{0x0101, 0x0202, 0x0303} {
		if err := writeMessage(conn, testQuery(t, id)); err != nil {
			t.Fatalf("write query 0x%x: %v", id, err)
		}
		response, err := readMessage(conn)
		if err != nil {
			t.Fatalf("read answer 0x%x: %v", id, err)
		}
		checkAnswer(t, response, id)
	}
}

// Pipelined TCP queries beyond the per-connection in-flight bound are held in
// the kernel's receive queue and still all answered; the connection is neither
// dropped nor allowed to grow an unbounded writer queue.
func TestForwarderPipelinesMoreTCPQueriesThanInFlightBound(t *testing.T) {
	upstreamPort := startFakeUpstream(t)
	conf := writeResolvConf(t, "nameserver 127.0.0.1\n")

	forwarder := New([]string{"127.0.0.1"}, Options{
		Port:         -1,
		UpstreamPort: upstreamPort,
		ResolvConf:   conf,
		Timeout:      2 * time.Second,
	})
	if err := forwarder.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer forwarder.Stop()

	conn, err := net.Dial("tcp", forwarder.ListenAddresses()[0])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	const total = maxTCPInFlight + 36
	for i := 1; i <= total; i++ {
		id := uint16(i)
		query := testQueryNamed(t, id, fmt.Sprintf("p%d.example.com.", id))
		if err := writeMessage(conn, query); err != nil {
			t.Fatalf("write query %d: %v", id, err)
		}
	}

	seen := make(map[uint16]bool, total)
	for range total {
		response, err := readMessage(conn)
		if err != nil {
			t.Fatalf("read answer after %d: %v", len(seen), err)
		}
		var parser dnsmessage.Parser
		header, err := parser.Start(response)
		if err != nil {
			t.Fatalf("parse response: %v", err)
		}
		if !header.Response || header.ID == 0 {
			t.Fatalf("unexpected response header %+v", header)
		}
		seen[header.ID] = true
	}
	if len(seen) != total {
		t.Errorf("received %d distinct answers, want %d", len(seen), total)
	}
}

func writeResolvConf(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func testQuery(t *testing.T, id uint16) []byte {
	t.Helper()
	builder := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: id, RecursionDesired: true})
	if err := builder.StartQuestions(); err != nil {
		t.Fatal(err)
	}
	if err := builder.Question(dnsmessage.Question{
		Name:  dnsmessage.MustNewName("example.com."),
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

func testResponse(query []byte) []byte {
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

func checkAnswer(t *testing.T, response []byte, id uint16) {
	t.Helper()
	if err := checkResponse(response, id); err != nil {
		t.Fatal(err)
	}
}

func checkResponse(response []byte, id uint16) error {
	var parser dnsmessage.Parser
	header, err := parser.Start(response)
	if err != nil {
		return fmt.Errorf("parse response: %w", err)
	}
	if header.ID != id || !header.Response {
		return fmt.Errorf("header = %+v, want a response with id 0x%x", header, id)
	}
	return nil
}

func askUDP(t *testing.T, address string, query []byte) []byte {
	t.Helper()
	response, err := queryUDP(address, query)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func queryUDP(address string, query []byte) ([]byte, error) {
	conn, err := net.Dial("udp", address)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	buf := make([]byte, 65535)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), buf[:n]...), nil
}

func askTCP(t *testing.T, address string, query []byte) []byte {
	t.Helper()
	response, err := queryTCP(address, query)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func queryTCP(address string, query []byte) ([]byte, error) {
	conn, err := net.Dial("tcp", address)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if err := writeMessage(conn, query); err != nil {
		return nil, err
	}
	return readMessage(conn)
}

// startFakeUpstream listens on the same loopback port over UDP and TCP and
// answers every query with its own header flipped to a response.
func startFakeUpstream(t *testing.T) int {
	t.Helper()

	var udpConn *net.UDPConn
	var tcpListener *net.TCPListener
	port := 0
	// UDP picks an ephemeral port first, then TCP has to take the same one.
	// A port can be free for UDP and taken for TCP, so retry a few picks
	// instead of failing the whole run on that race.
	for attempt := 0; attempt < 20; attempt++ {
		udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		candidate := udp.LocalAddr().(*net.UDPAddr).Port
		tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: candidate})
		if err != nil {
			_ = udp.Close()
			continue
		}
		udpConn, tcpListener, port = udp, tcp, candidate
		break
	}
	if tcpListener == nil {
		t.Fatal("could not find a loopback port free for both UDP and TCP")
	}
	t.Cleanup(func() { _ = udpConn.Close() })
	t.Cleanup(func() { _ = tcpListener.Close() })

	go func() {
		buf := make([]byte, 65535)
		for {
			n, client, err := udpConn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			response := testResponse(buf[:n])
			if response == nil {
				continue
			}
			_, _ = udpConn.WriteToUDP(response, client)
		}
	}()

	go func() {
		for {
			conn, err := tcpListener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				for {
					query, err := readMessage(conn)
					if err != nil {
						return
					}
					response := testResponse(query)
					if response == nil {
						return
					}
					if err := writeMessage(conn, response); err != nil {
						return
					}
				}
			}()
		}
	}()

	return port
}

// MaxConcurrent is an optional admission limit, not a drop threshold: queries
// past it wait in a lightweight queue and all of them are answered.
func TestMaxConcurrentQueuesInsteadOfDropping(t *testing.T) {
	upstream := startCountingUpstream(t, func(query []byte) []byte { return answerWithA(query, 300) })
	upstream.delay.Store(int64(30 * time.Millisecond))
	conf := writeResolvConf(t, "nameserver 127.0.0.1\n")

	forwarder := New([]string{"127.0.0.1"}, Options{
		Port:          -1,
		UpstreamPort:  upstream.port,
		ResolvConf:    conf,
		Timeout:       2 * time.Second,
		MaxConcurrent: 1,
	})
	if err := forwarder.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer forwarder.Stop()

	address := forwarder.ListenAddresses()[0]
	const clients = 5
	var wg sync.WaitGroup
	errs := make(chan error, clients)
	for i := 1; i <= clients; i++ {
		wg.Add(1)
		go func(id uint16) {
			defer wg.Done()
			query := testQueryNamed(t, id, fmt.Sprintf("q%d.example.com.", id))
			response, err := queryUDP(address, query)
			if err != nil {
				errs <- fmt.Errorf("query %d: %w", id, err)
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
	if got := upstream.queries.Load(); got != clients {
		t.Errorf("upstream saw %d queries, want %d", got, clients)
	}
}
