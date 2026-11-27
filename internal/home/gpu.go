package home

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// GPU modes: which kind of model currently owns the GPU.
const (
	gpuLLM   = "llm"
	gpuImage = "image" // ComfyUI: images and clips
	gpuSound = "sound" // the Foley service
)

// gpuArbiter shares one GPU between the LLM and the image model, which don't fit in its
// memory together. Any number of jobs of the current mode run at once; a job of the other
// mode waits for them to finish, then switchTo frees the old model before it starts. An
// unknown mode (at startup) counts as needing a switch, so whatever an earlier run left
// loaded gets freed too.
type gpuArbiter struct {
	switchTo func(ctx context.Context, mode string) error

	mu      sync.Mutex
	mode    string
	active  int
	changed chan struct{} // closed (and replaced) whenever active drops to 0

	// switching is held for the duration of a mode switch, so same-mode jobs that arrive
	// meanwhile wait for the old model to be gone instead of loading alongside it.
	switching sync.Mutex

	// idle > 0: once no job has used the GPU for this long, idleFree runs and the mode resets,
	// so a model isn't kept loaded for nobody (see Config.IdleFree). gen tells a timer whether
	// a job came and went since it was set.
	idle     time.Duration
	idleFree func(ctx context.Context) error
	gen      uint64
}

func newGPUArbiter(switchTo func(ctx context.Context, mode string) error) *gpuArbiter {
	return &gpuArbiter{switchTo: switchTo, changed: make(chan struct{})}
}

// freeWhenIdle makes the arbiter call free after d without any job (d <= 0: never).
func (g *gpuArbiter) freeWhenIdle(d time.Duration, free func(ctx context.Context) error) {
	g.idle, g.idleFree = d, free
}

func (g *gpuArbiter) idleTimeout(gen uint64) {
	g.mu.Lock()
	if g.active > 0 || g.gen != gen || g.mode == "" {
		g.mu.Unlock()
		return
	}
	g.mode = "" // the next job of any kind frees whatever is left before it starts
	g.mu.Unlock()

	g.switching.Lock()
	defer g.switching.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := g.idleFree(ctx); err != nil {
		slog.Warn("freeing idle models failed", "err", err)
	} else {
		slog.Info("freed idle models", "after", g.idle)
	}
}

// acquire waits until a job of this mode may use the GPU. Call release when done.
func (g *gpuArbiter) acquire(ctx context.Context, mode string) (release func(), err error) {
	for {
		g.mu.Lock()
		if g.active == 0 || g.mode == mode {
			needSwitch := g.mode != mode
			g.mode = mode
			g.active++
			g.gen++
			g.mu.Unlock()

			g.switching.Lock()
			if needSwitch && g.switchTo != nil {
				// A failed switch isn't fatal: the job may still fit, and if it doesn't, its
				// own error says so more usefully than this would.
				if err := g.switchTo(ctx, mode); err != nil {
					slog.Warn("freeing the GPU for the next job failed", "mode", mode, "err", err)
				}
			}
			g.switching.Unlock()
			return g.release, nil
		}
		ch := g.changed
		g.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (g *gpuArbiter) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.active--
	if g.active == 0 {
		close(g.changed)
		g.changed = make(chan struct{})
		if g.idle > 0 && g.idleFree != nil {
			gen := g.gen
			time.AfterFunc(g.idle, func() { g.idleTimeout(gen) })
		}
	}
}
