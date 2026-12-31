package dnsproxy

// The forwarder's memory: answers it can repeat without asking upstream again,
// and the queries already being asked. A tunnel of a dozen clients asking the
// same names - every page load is a burst of them - otherwise turns into the
// same number of upstream round trips, and each of those is a fresh UDP socket,
// a fresh id and a wait.
//
// What is cached is decided by the answer itself, never by a fixed guess: the
// smallest TTL in the message bounds it, a negative answer takes its lifetime
// from the SOA the authority put there (RFC 2308), and a truncated, refused or
// failed answer is not kept at all. TTLs are counted down as the entry ages, so
// a client never receives a lifetime longer than the one the authority granted.

import (
	"container/list"
	"errors"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	// defaultCacheSize is how many questions a forwarder remembers. A busy
	// tunnel sees a few hundred distinct names; the ceiling is what keeps a
	// resolver that answers for the whole internet from growing the process.
	// 2048 entries cover a small deployment comfortably while halving the
	// worst-case heap held by each server's cache.
	defaultCacheSize = 2048

	// maxCacheTTL is the longest an answer is served from memory, whatever
	// the authority granted. A day-old address handed out because its TTL
	// said so is worse than one more question.
	maxCacheTTL = time.Hour

	// minServedTTL is what a record's TTL is floored at while it is being
	// counted down: zero means "do not cache this" to many clients, and the
	// entry is dropped the moment it expires anyway.
	minServedTTL = 1
)

// cacheKey identifies one question. The name is case-folded: DNS names are
// case-insensitive, and the answer is rebuilt with the exact question the
// client asked (which keeps a client's 0x20-mixed-case validation working).
// The EDNS fields are part of the key because the answer's size and its DNSSEC
// records depend on them.
type cacheKey struct {
	name    string
	qtype   dnsmessage.Type
	qclass  dnsmessage.Class
	do      bool
	udpSize uint16
}

// cacheKeyFor reports the key a query's answer would be filed under, and
// whether this is a question the cache can answer at all. Anything but a
// single-question, recursion-desired standard query - a response, an update, a
// query carrying a TSIG or a second question - is left to the upstreams.
func cacheKeyFor(query []byte) (key cacheKey, question dnsmessage.Question, id uint16, ok bool) {
	if len(query) < 12 {
		return cacheKey{}, dnsmessage.Question{}, 0, false
	}
	id = uint16(query[0])<<8 | uint16(query[1])

	var parser dnsmessage.Parser
	header, err := parser.Start(query)
	// OpCode 0 is a standard query; dnsmessage names no constant for it.
	if err != nil || header.Response || header.OpCode != 0 || !header.RecursionDesired {
		return cacheKey{}, dnsmessage.Question{}, 0, false
	}
	questions, err := parser.AllQuestions()
	if err != nil || len(questions) != 1 {
		return cacheKey{}, dnsmessage.Question{}, 0, false
	}
	if err := parser.SkipAllAnswers(); err != nil {
		return cacheKey{}, dnsmessage.Question{}, 0, false
	}
	if err := parser.SkipAllAuthorities(); err != nil {
		return cacheKey{}, dnsmessage.Question{}, 0, false
	}

	key = cacheKey{
		name:   strings.ToLower(questions[0].Name.String()),
		qtype:  questions[0].Type,
		qclass: questions[0].Class,
	}

	opts := 0
	for {
		header, err := parser.AdditionalHeader()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			break
		}
		if err != nil || header.Type != dnsmessage.TypeOPT {
			// Cookies, TSIG, a second OPT: not a plain question, and an
			// answer cached under it could be wrong for the next client.
			return cacheKey{}, dnsmessage.Question{}, 0, false
		}
		if opts++; opts > 1 {
			return cacheKey{}, dnsmessage.Question{}, 0, false
		}
		// For an OPT record the class field carries the sender's UDP
		// payload size, and the top bit of the TTL field is DO.
		key.udpSize = uint16(header.Class)
		key.do = header.TTL&(1<<15) != 0
		if err := parser.SkipAdditional(); err != nil {
			return cacheKey{}, dnsmessage.Question{}, 0, false
		}
	}

	return key, questions[0], id, true
}

// cachedAnswer is one answer and the lifetime left to it. The message is kept
// unpacked: serving it is a copy with the client's id and its TTLs counted
// down, and unpacking on every hit would cost more than the copy.
type cachedAnswer struct {
	key     cacheKey
	message dnsmessage.Message
	stored  time.Time
	expires time.Time
}

// answerCache is a size-bounded least-recently-used set of answers.
type answerCache struct {
	size int
	now  func() time.Time

	mu      sync.Mutex
	order   *list.List
	entries map[cacheKey]*list.Element
}

func newAnswerCache(size int) *answerCache {
	return &answerCache{
		size:    size,
		now:     time.Now,
		order:   list.New(),
		entries: make(map[cacheKey]*list.Element, size),
	}
}

// lookup answers a query from memory. It reports whether the entry is fresh,
// expired-but-servable while a refresh runs (stale), or absent. remaining is
// how much fresh lifetime the entry has left, which lets the caller prefetch
// close to expiry. Anything that cannot be rebuilt is treated as a miss; the
// caller then asks upstream, which is always the correct fallback.
func (c *answerCache) lookup(key cacheKey, question dnsmessage.Question, id uint16, staleWindow time.Duration) (response []byte, stale, hit bool, remaining time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	element, ok := c.entries[key]
	if !ok {
		return nil, false, false, 0
	}
	answer := element.Value.(*cachedAnswer)
	now := c.now()

	if now.Before(answer.expires) {
		c.order.MoveToFront(element)
		response, ok := serve(answer, question, id, now.Sub(answer.stored))
		if !ok {
			c.removeLocked(element)
			return nil, false, false, 0
		}
		return response, false, true, answer.expires.Sub(now)
	}
	if staleWindow > 0 && now.Before(answer.expires.Add(staleWindow)) {
		c.order.MoveToFront(element)
		response, ok := serve(answer, question, id, now.Sub(answer.stored))
		if !ok {
			c.removeLocked(element)
			return nil, false, false, 0
		}
		return response, true, true, 0
	}
	c.removeLocked(element)
	return nil, false, false, 0
}

// put stores an answer if its own records say it may be stored. The response is
// the upstream's, id and all; nothing is stored when its lifetime is not clear,
// so an unusual answer only ever costs the upstream round trip it already cost.
func (c *answerCache) put(key cacheKey, response []byte) {
	var message dnsmessage.Message
	if err := message.Unpack(response); err != nil {
		return
	}
	ttl, ok := answerTTL(&message)
	if !ok {
		return
	}

	now := c.now()
	answer := &cachedAnswer{key: key, message: message, stored: now, expires: now.Add(ttl)}

	c.mu.Lock()
	defer c.mu.Unlock()
	if element, hit := c.entries[key]; hit {
		element.Value = answer
		c.order.MoveToFront(element)
		return
	}
	c.entries[key] = c.order.PushFront(answer)
	for len(c.entries) > c.size {
		oldest := c.order.Back()
		if oldest == nil {
			return
		}
		c.removeLocked(oldest)
	}
}

func (c *answerCache) removeLocked(element *list.Element) {
	c.order.Remove(element)
	delete(c.entries, element.Value.(*cachedAnswer).key)
}

// answerTTL is how long an answer may be kept, taken from the records it
// carries. A positive answer is bounded by its smallest TTL; a negative one -
// no records of the asked type - by the SOA's minimum (RFC 2308 section 5),
// which is the one field that says how long "this name has nothing" holds.
func answerTTL(message *dnsmessage.Message) (time.Duration, bool) {
	if message.Header.Truncated {
		return 0, false
	}
	switch message.Header.RCode {
	case dnsmessage.RCodeSuccess, dnsmessage.RCodeNameError:
	default:
		return 0, false
	}

	shortest := uint32(0)
	found := false
	consider := func(ttl uint32) {
		if !found || ttl < shortest {
			shortest, found = ttl, true
		}
	}

	for _, record := range message.Answers {
		if _, opt := record.Body.(*dnsmessage.OPTResource); opt {
			continue
		}
		consider(record.Header.TTL)
	}
	for _, record := range message.Authorities {
		if soa, ok := record.Body.(*dnsmessage.SOAResource); ok {
			consider(min(record.Header.TTL, soa.MinTTL))
			continue
		}
		if _, opt := record.Body.(*dnsmessage.OPTResource); opt {
			continue
		}
		consider(record.Header.TTL)
	}

	if !found || shortest == 0 {
		return 0, false
	}
	ttl := time.Duration(shortest) * time.Second

	return min(ttl, maxCacheTTL), true
}

// serve rebuilds a stored answer for one client: its own id, its own question -
// a client that mixed the case of the name expects it back the way it sent it -
// and every TTL counted down by the time the entry has been waiting.
func serve(answer *cachedAnswer, question dnsmessage.Question, id uint16, age time.Duration) ([]byte, bool) {
	message := answer.message
	message.Header.ID = id
	message.Questions = []dnsmessage.Question{question}
	message.Answers = aged(message.Answers, age)
	message.Authorities = aged(message.Authorities, age)
	message.Additionals = aged(message.Additionals, age)

	response, err := message.Pack()
	if err != nil {
		return nil, false
	}

	return response, true
}

// aged copies a section with its TTLs reduced by age. The records' bodies are
// shared with the stored message, which is safe because nothing here writes to
// them; the OPT pseudo-record is left alone, because its TTL field carries the
// extended rcode and the DO bit rather than a lifetime.
func aged(records []dnsmessage.Resource, age time.Duration) []dnsmessage.Resource {
	if len(records) == 0 {
		return nil
	}
	seconds := uint32(age / time.Second)
	out := make([]dnsmessage.Resource, len(records))
	copy(out, records)
	for i := range out {
		if _, opt := out[i].Body.(*dnsmessage.OPTResource); opt {
			continue
		}
		if out[i].Header.TTL > seconds {
			out[i].Header.TTL -= seconds
			continue
		}
		out[i].Header.TTL = minServedTTL
	}

	return out
}
