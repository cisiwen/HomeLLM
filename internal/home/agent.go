// Package home is the home server: it stays connected to the signalling server, handles QR
// pairing, and answers each phone's WebRTC offer with a peer connection that serves LLM
// requests over data channels.
package home

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/pion/webrtc/v4"

	"github.com/wweng/homellm/protocol"
)

// PairingTTL is how long a pairing QR code stays valid.
const PairingTTL = 5 * time.Minute

// PairCodeTTL is how long a typed pairing code (protocol.NewPairCode) stays valid.
const PairCodeTTL = 10 * time.Minute

// Config configures an Agent.
type Config struct {
	// SignalURL is the signalling WebSocket this server connects to, e.g. ws://localhost:8090/ws.
	SignalURL string
	// PublicSignalURL is the signalling URL phones should use, put into the pairing QR. It
	// differs from SignalURL when this server reaches signalling over localhost. Defaults to
	// SignalURL.
	PublicSignalURL string
	ICEServers      []webrtc.ICEServer
	Backend         Backend
	// Images generates images from prompts; nil turns image generation off. It shares the
	// GPU with Backend (see gpuArbiter).
	Images ImageBackend
	// Videos animates images into short clips; nil turns it off. Shares the GPU like Images.
	Videos VideoBackend
	// Sound adds soundtracks to clips; nil turns it off. Shares the GPU too.
	Sound SoundBackend
	// Restyle redraws photos in another style (e.g. cartoon); nil turns it off. Shares the
	// GPU like Images.
	Restyle RestyleBackend
	// Music composes background tracks (in ComfyUI, so the image GPU mode) and Mixer lays them
	// under clips; music is off unless both are set.
	Music MusicBackend
	Mixer *Mixer
	// MaxConcurrent is how many generations run at once across all phones; others queue.
	MaxConcurrent int
	// IdleFree, when > 0, unloads the picture/video/sound models once nothing has used them for
	// this long. On a Mac the GPU shares main memory with every other app (Studio, the dubbing
	// studio, the chat model), and ComfyUI otherwise keeps a model (15 GB for Kontext) loaded
	// until HomeLLM's next chat. The chat model is left to Ollama's own keep-alive.
	IdleFree time.Duration
	// ContextTokens is the model's context size. Requests drop their oldest messages to fit,
	// leaving room for the reply. 0 disables trimming.
	ContextTokens int
	// Chats saves each user's chat conversations on this PC; nil keeps no history (each
	// request then carries the whole conversation, as the Android app's do).
	Chats *ChatStore
	// Apps are web apps on this PC that paired clients may use over ChannelHTTP, by name
	// (e.g. "dubbing" -> http://127.0.0.1:8000). See ParseApps.
	Apps map[string]*url.URL
	// Approve asks the owner whether userID may pair. It must return within ctx's deadline.
	Approve func(ctx context.Context, userID string) bool
}

// Agent is a running home server.
type Agent struct {
	cfg   Config
	id    *Identity
	slots chan struct{}
	// imageSlots runs one image job at a time; gpu decides whether the LLM or the image
	// model has the GPU.
	imageSlots chan struct{}
	gpu        *gpuArbiter

	// held keeps finished clips whose phone had disconnected, per user, until they say hello
	// again (see session.deliverHeld).
	heldMu sync.Mutex
	held   map[string][]heldClip

	// instance identifies this process, so a "replaced" message can tell this process's own
	// reconnect apart from a second copy of the server running with the same identity.
	instance string

	mu       sync.Mutex
	ws       *websocket.Conn // current signalling connection, nil while reconnecting
	sessions map[string]*session
	// pairCodes are the typed pairing codes handed out and not yet used, by their lookup.
	pairCodes map[string]pairCode
}

type pairCode struct {
	code    string // normalized
	expires time.Time
}

// pingInterval is how often the agent pings signalling; a link with no pong for three
// intervals is treated as dead.
const pingInterval = time.Minute

var errDuplicate = errors.New("replaced by another instance")

// NewAgent creates an agent; call Run to start it.
func NewAgent(cfg Config, id *Identity) *Agent {
	if cfg.PublicSignalURL == "" {
		cfg.PublicSignalURL = cfg.SignalURL
	}
	if cfg.MaxConcurrent < 1 {
		cfg.MaxConcurrent = 1
	}
	a := &Agent{cfg: cfg, id: id, instance: randomHex(8), slots: make(chan struct{}, cfg.MaxConcurrent),
		imageSlots: make(chan struct{}, 1), sessions: map[string]*session{}, held: map[string][]heldClip{},
		pairCodes: map[string]pairCode{}}
	a.gpu = newGPUArbiter(a.freeGPUFor)
	a.gpu.freeWhenIdle(cfg.IdleFree, func(ctx context.Context) error { return a.freeGPUFor(ctx, gpuLLM) })
	return a
}

// Run keeps the signalling connection up until ctx is cancelled, reconnecting with backoff.
// Existing peer connections are unaffected by signalling dropping: they're direct.
func (a *Agent) Run(ctx context.Context) error {
	delay := time.Second
	for {
		started := time.Now()
		err := a.runOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errDuplicate) {
			// Another copy of this server is running with the same identity. Reconnecting
			// would just kick it off in turn, forever, so let the newer one win.
			return errors.New("another HomeLLM server with this identity (" + a.id.DeviceID + ") connected; stopping this one")
		}
		if time.Since(started) > time.Minute {
			delay = time.Second // it was a healthy connection; reconnect quickly
		}
		wait := delay + time.Duration(rand.Int64N(int64(delay)))
		slog.Warn("signalling disconnected; reconnecting", "err", err, "in", wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		delay = min(delay*2, 30*time.Second)
	}
}

func (a *Agent) runOnce(ctx context.Context) error {
	u, err := url.Parse(a.cfg.SignalURL)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("role", "home")
	q.Set("device_id", a.id.DeviceID)
	q.Set("name", a.id.Name)
	q.Set("instance", a.instance)
	u.RawQuery = q.Encode()

	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	ws, _, err := websocket.Dial(dctx, u.String(), &websocket.DialOptions{
		HTTPHeader: http.Header{protocol.HeaderDeviceSecret: {a.id.DeviceSecret}},
	})
	cancel()
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)

	a.mu.Lock()
	a.ws = ws
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if a.ws == ws {
			a.ws = nil
		}
		a.mu.Unlock()
	}()
	slog.Info("connected to signalling", "url", a.cfg.SignalURL, "device", a.id.DeviceID, "name", a.id.Name)

	cctx, stop := context.WithCancel(ctx)
	defer stop()
	var lastPong atomic.Int64
	lastPong.Store(time.Now().UnixNano())
	go func() {
		// Keeps API Gateway from closing an idle connection, and notices a silently dead link
		// (e.g. the router rebooted) instead of waiting forever.
		t := time.NewTicker(pingInterval)
		defer t.Stop()
		for {
			select {
			case <-cctx.Done():
				return
			case <-t.C:
				if time.Since(time.Unix(0, lastPong.Load())) > 3*pingInterval {
					slog.Warn("no pong from signalling; reconnecting")
					ws.CloseNow()
					return
				}
				a.send(cctx, protocol.Signal{Action: protocol.ActionPing})
			}
		}
	}()

	for {
		var msg protocol.Signal
		if err := wsjson.Read(cctx, ws, &msg); err != nil {
			return err
		}
		switch msg.Action {
		case protocol.ActionPong:
			lastPong.Store(time.Now().UnixNano())
		case protocol.ActionReplaced:
			if msg.Instance != a.instance {
				return errDuplicate
			}
			return errors.New("signalling switched to this server's own newer connection")
		default:
			a.handle(cctx, msg)
		}
	}
}

func (a *Agent) send(ctx context.Context, s protocol.Signal) error {
	a.mu.Lock()
	ws := a.ws
	a.mu.Unlock()
	if ws == nil {
		return errors.New("not connected to signalling")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return wsjson.Write(ctx, ws, s)
}

func (a *Agent) handle(ctx context.Context, msg protocol.Signal) {
	switch msg.Action {
	case protocol.ActionPairRequest:
		if pc, ok := a.takePairCode(msg.Code); ok {
			// Typing the code shown on this PC is the approval: only someone who can see it
			// could have entered it. Send the public key, vouched for by the code.
			proof, _ := json.Marshal(protocol.NewPairCodeProof(pc.code, a.id.DeviceID, a.id.PrivateKey.Public().(ed25519.PublicKey)))
			slog.Info("pairing", "user", msg.UserID, "approved", true, "via", "code")
			a.send(ctx, protocol.Signal{Action: protocol.ActionPairResponse, RequestID: msg.RequestID, Approved: true, Payload: proof})
			return
		}
		go func() {
			actx, cancel := context.WithTimeout(ctx, 80*time.Second)
			defer cancel()
			ok := a.cfg.Approve != nil && a.cfg.Approve(actx, msg.UserID)
			slog.Info("pairing", "user", msg.UserID, "approved", ok)
			a.send(ctx, protocol.Signal{Action: protocol.ActionPairResponse, RequestID: msg.RequestID, Approved: ok})
		}()

	case protocol.ActionSignal:
		var neg protocol.Negotiation
		if err := json.Unmarshal(msg.Payload, &neg); err != nil || neg.Type != "offer" || msg.Session == "" {
			slog.Warn("ignoring malformed signal", "session", msg.Session)
			return
		}
		// Gathering ICE candidates takes up to a few seconds; don't block the read loop.
		go a.answer(ctx, msg.Session, msg.UserID, neg)

	case protocol.ActionError:
		slog.Warn("signalling error", "message", msg.Message, "session", msg.Session)
	}
}

func (a *Agent) answer(ctx context.Context, sessionID, userID string, offer protocol.Negotiation) {
	a.mu.Lock()
	old := a.sessions[sessionID]
	a.mu.Unlock()
	if old != nil {
		// The phone is renegotiating (e.g. after switching networks); start fresh.
		old.close()
	}

	s, answer, err := newSession(a, sessionID, userID, offer)
	if err != nil {
		slog.Warn("answering offer failed", "session", sessionID, "err", err)
		return
	}
	a.mu.Lock()
	a.sessions[sessionID] = s
	a.mu.Unlock()

	payload, _ := json.Marshal(answer)
	if err := a.send(ctx, protocol.Signal{Action: protocol.ActionSignal, Session: sessionID, Payload: payload}); err != nil {
		slog.Warn("sending answer failed", "session", sessionID, "err", err)
		s.close()
	}
}

func (a *Agent) removeSession(s *session) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Only if it's still the current one: a replaced session's late close mustn't remove its
	// replacement.
	if a.sessions[s.id] == s {
		delete(a.sessions, s.id)
	}
}

// PairingCode is a typed pairing code to show the owner.
type PairingCode struct {
	Code      string `json:"code"` // e.g. "7KQM2-XRD4P"
	Name      string `json:"name"`
	ExpiresAt int64  `json:"expires_at"` // unix seconds
}

// NewPairingCode registers a fresh typed pairing code (see protocol/paircode.go). Codes are
// single use; any earlier unused codes stay valid until they expire.
func (a *Agent) NewPairingCode(ctx context.Context) (PairingCode, error) {
	code := protocol.NewPairCode()
	norm := protocol.NormalizePairCode(code)
	lookup := protocol.PairCodeLookup(norm)
	expires := time.Now().Add(PairCodeTTL)
	if err := a.send(ctx, protocol.Signal{Action: protocol.ActionPairOpen, Code: lookup, ExpiresAt: expires.Unix()}); err != nil {
		return PairingCode{}, err
	}
	a.mu.Lock()
	for k, v := range a.pairCodes {
		if time.Now().After(v.expires) {
			delete(a.pairCodes, k)
		}
	}
	a.pairCodes[lookup] = pairCode{code: norm, expires: expires}
	a.mu.Unlock()
	return PairingCode{Code: code, Name: a.id.Name, ExpiresAt: expires.Unix()}, nil
}

// takePairCode consumes the typed code a pair_request redeemed, if it's one of ours.
func (a *Agent) takePairCode(lookup string) (pairCode, bool) {
	if !protocol.IsPairCodeLookup(lookup) {
		return pairCode{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	pc, ok := a.pairCodes[lookup]
	delete(a.pairCodes, lookup)
	return pc, ok && time.Now().Before(pc.expires)
}

// NewPairingQR registers a fresh one-time pairing code and returns the QR payload to show.
func (a *Agent) NewPairingQR(ctx context.Context) (protocol.PairingQR, error) {
	code := randomHex(16) // 128 bits: unguessable within its lifetime
	err := a.send(ctx, protocol.Signal{Action: protocol.ActionPairOpen, Code: code, ExpiresAt: time.Now().Add(PairingTTL).Unix()})
	if err != nil {
		return protocol.PairingQR{}, err
	}
	return protocol.PairingQR{
		V:        1,
		Signal:   a.cfg.PublicSignalURL,
		DeviceID: a.id.DeviceID,
		Name:     a.id.Name,
		Code:     code,
		Pub:      a.id.PublicKeyBase64(),
	}, nil
}

// Connected reports whether the signalling connection is currently up.
func (a *Agent) Connected() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ws != nil
}

// freeGPUFor unloads every model that would be in the way of mode: everything that isn't
// that mode's own. Images and Videos are usually the same ComfyUI; freeing it twice is harmless.
func (a *Agent) freeGPUFor(ctx context.Context, mode string) error {
	var errs []error
	if mode != gpuLLM {
		if u, ok := a.cfg.Backend.(Unloader); ok {
			errs = append(errs, u.Unload(ctx))
		}
	}
	if mode != gpuImage {
		if a.cfg.Images != nil {
			errs = append(errs, a.cfg.Images.Free(ctx))
		}
		if a.cfg.Videos != nil {
			errs = append(errs, a.cfg.Videos.Free(ctx))
		}
		if a.cfg.Restyle != nil {
			errs = append(errs, a.cfg.Restyle.Free(ctx))
		}
		if a.cfg.Music != nil {
			errs = append(errs, a.cfg.Music.Free(ctx))
		}
	}
	if mode != gpuSound && a.cfg.Sound != nil {
		errs = append(errs, a.cfg.Sound.Free(ctx))
	}
	return errors.Join(errs...)
}

// A finished clip waiting for its phone to come back.
type heldClip struct {
	done    protocol.Peer
	video   Video
	expires time.Time
}

const (
	heldClipTTL    = time.Hour
	maxHeldPerUser = 3
)

func (a *Agent) hold(userID string, c heldClip) {
	a.heldMu.Lock()
	defer a.heldMu.Unlock()
	clips := append(a.held[userID], c)
	if len(clips) > maxHeldPerUser {
		clips = clips[len(clips)-maxHeldPerUser:]
	}
	a.held[userID] = clips
}

// takeHeld returns and forgets a user's unexpired held clips.
func (a *Agent) takeHeld(userID string) []heldClip {
	a.heldMu.Lock()
	defer a.heldMu.Unlock()
	var out []heldClip
	for _, c := range a.held[userID] {
		if time.Now().Before(c.expires) {
			out = append(out, c)
		}
	}
	delete(a.held, userID)
	return out
}

// canMakeMusic says whether music is on: a composer and a mixer.
// appNames lists the relayed web apps for hello, sorted.
func (a *Agent) appNames() []string {
	names := make([]string, 0, len(a.cfg.Apps))
	for n := range a.cfg.Apps {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (a *Agent) canMakeMusic() bool { return a.cfg.Music != nil && a.cfg.Mixer != nil }
