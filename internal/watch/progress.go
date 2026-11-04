package watch

import "sync"

// Step is how far the running search has got. Total counts one step per site and keyword, plus sending.
type Step struct {
	Site, Keyword string
	Done, Total   int
}

// Progress holds the search running right now, for the web page. A nil Progress records nothing.
type Progress struct {
	mu      sync.Mutex
	id      int64
	step    Step
	running bool
}

func (p *Progress) set(id int64, st Step) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.id, p.step, p.running = id, st, true
	p.mu.Unlock()
}

func (p *Progress) clear() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.running = false
	p.mu.Unlock()
}

// Current returns the running search and its step, or false when nothing runs.
func (p *Progress) Current() (int64, Step, bool) {
	if p == nil {
		return 0, Step{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.id, p.step, p.running
}
