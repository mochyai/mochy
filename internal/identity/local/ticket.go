package local

import (
	"crypto/rand"
	"crypto/sha256"
	"sync"
	"time"
)

// TicketParam is the query parameter of the page request that carries a
// ticket.
const TicketParam = "ticket"

// TicketTTL bounds how long an unused one-time launch ticket remains valid.
// maxOpenTickets caps concurrent unspent launch tickets in memory.
const (
	TicketTTL      = 2 * time.Minute
	maxOpenTickets = 64
)

// ticketState is the part of Provider the tickets keep.
type ticketState struct {
	requireTicket bool
	mu            sync.Mutex
	open          map[[sha256.Size]byte]time.Time
}

// RequireTickets makes Grant set the cookie only for a page request that
// carries an unused ticket from Ticket. Without it, any direct loopback
// request is granted the cookie, so any local process, or another OS
// user on the same machine, gets the token by asking for the page. Call it
// before serving.
func (p *Provider) RequireTickets() { p.requireTicket = true }

// Ticket returns a single-use ticket for one page load: the desktop shell
// puts it in the URL a window opens, and Grant trades it for the cookie.
// Expired tickets are pruned and the pool is bounded to maxOpenTickets by
// evicting the oldest ticket when full.
func (p *Provider) Ticket() string {
	s := rand.Text()
	now := p.clk.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.open == nil {
		p.open = map[[sha256.Size]byte]time.Time{}
	}
	for k, exp := range p.open {
		if !now.Before(exp) {
			delete(p.open, k)
		}
	}
	for len(p.open) >= maxOpenTickets {
		var oldestKey [sha256.Size]byte
		var oldestExp time.Time
		first := true
		for k, exp := range p.open {
			if first || exp.Before(oldestExp) {
				oldestKey, oldestExp, first = k, exp, false
			}
		}
		delete(p.open, oldestKey)
	}
	p.open[sha256.Sum256([]byte(s))] = now.Add(TicketTTL)
	return s
}

// take spends ticket s; an empty, unknown, expired, or spent ticket is false.
func (p *Provider) take(s string) bool {
	if s == "" {
		return false
	}
	d := sha256.Sum256([]byte(s))
	now := p.clk.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	exp, ok := p.open[d]
	if !ok {
		return false
	}
	delete(p.open, d)
	return now.Before(exp)
}
