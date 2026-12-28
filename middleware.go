package quietmetrics

import (
	"cmp"
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"go.laravel.com/web"
)

// TrackPageview is the middleware that marks a request as tracked. Attach it
// to the web group or to routes; a page that runs it twice counts once.
type TrackPageview struct{}

// Handle marks the request, whose pageview is sent after the response.
func (TrackPageview) Handle(r *web.Request, next web.Next) *web.Response {
	if current := currentRequest(r); current != nil {
		current.tracked.Store(true)
	}

	return next(r)
}

// request est ce que le paquet retient d'une requête. Un gestionnaire qui
// dépasse son délai continue dans sa goroutine : ce qui change ici après la
// création est protégé.
type request struct {
	metrics  *Metrics
	visit    Visit
	optedOut bool
	prefetch bool
	tracked  atomic.Bool

	mu    sync.Mutex
	proof string
}

type requestKey struct{}

func currentRequest(ctx context.Context) *request {
	current, _ := ctx.Value(requestKey{}).(*request)

	return current
}

// proofToken rend le jeton de la requête, tiré au premier appel.
func (q *request) proofToken(sign func(message string) string) string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.proof == "" {
		q.proof = newProofToken(sign)
	}

	return q.proof
}

func (q *request) writtenProof() string {
	q.mu.Lock()
	defer q.mu.Unlock()

	return q.proof
}

// observe est le middleware global : marqueur d'exclusion, vérification du
// site, cookie de visite et envoi.
type observe struct {
	metrics *Metrics
}

func (o observe) Handle(r *web.Request, next web.Next) *web.Response {
	m := o.metrics
	if m.document != "" && r.URL.Path == siteVerificationPath &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead) {
		// Jamais en cache : couper l'option ou changer de clé prend effet au
		// prochain passage de la plateforme.
		return web.Text(m.document).
			WithHeader("Content-Type", "application/json").
			WithHeader("Cache-Control", "no-store")
	}

	// Le dernier l'emporte quand le paramètre se répète, comme en PHP.
	signal := ""
	for _, signal = range r.URL.Query()[optOutMarker] {
	}
	optOut, asked := optOutSignal(signal)
	language, _, _ := strings.Cut(r.Header.Get("Accept-Language"), ",")
	current := &request{
		metrics: m,
		visit: Visit{
			URL:       r.FullURL(),
			Referrer:  r.Referer(),
			IP:        r.IP(),
			UserAgent: r.UserAgent(),
			Language:  firstChars(strings.TrimSpace(language), 5),
			// Lu avant la suite : EncryptCookies retire de la requête les
			// cookies qu'il ne sait pas déchiffrer.
			Ongoing: r.CookieValue(visitMarker) == "1",
		},
		// L'URL prime sur le cookie : la page qui pose le refus n'est pas
		// comptée, celle qui le retire l'est de nouveau.
		optedOut: optOut || !asked && r.CookieValue(optOutMarker) == "1",
		prefetch: announcesPrefetch(r.Header.Get("Sec-Purpose"), r.Header.Get("Purpose"), r.Header.Get("X-Moz")),
	}

	r = r.WithContext(context.WithValue(r.Context(), requestKey{}, current))
	res := next(r)

	tracked := current.tracked.Load()
	if asked && (m.cfg.OptOutMiddleware || tracked) {
		if optOut {
			addCookie(r, res, optOutMarker, "1", optOutLifetime)
		} else {
			addCookie(r, res, optOutMarker, "", -1)
		}
	}

	status := cmp.Or(res.Status, http.StatusOK)
	if !tracked || current.optedOut || current.prefetch || r.ExpectsJSON() || r.IsAJAX() ||
		!isHTMLPageResponse(r.Method, status, res.Header.Get("Content-Type"), res.Header.Get("Content-Disposition")) {
		return res
	}

	addCookie(r, res, visitMarker, "1", visitLifetime)
	r.AfterResponse(func() {
		defer quiet()
		m.send(r.Context(), Hit{Visit: current.visit}, current.writtenProof())
		if status == http.StatusNotFound && m.cfg.Track404 {
			m.send(r.Context(), Hit{Event: "404", Props: Props{"path": r.URL.EscapedPath()}, Visit: current.visit}, "")
		}
	})

	return res
}

// addCookie écrit l'en-tête lui-même au lieu de passer par WithCookie, qui
// ajouterait le domaine de la session : le traceur JS écrit ces cookies sans
// domaine, il y en aurait deux du même nom. Pas de HttpOnly, il doit les lire.
func addCookie(r *web.Request, res *web.Response, name, value string, maxAge int) {
	cookie := http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		Secure: r.IsSecure(), SameSite: http.SameSiteLaxMode,
	}
	res.Header.Add("Set-Cookie", cookie.String())
}
