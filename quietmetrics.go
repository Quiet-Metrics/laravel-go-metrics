// Package quietmetrics measures the audience of a Laravel application with
// Quiet Metrics: pageviews and events are sent server side, signed, with no
// identification or tracking cookies.
//
// Install it in bootstrap/app.go, then choose what is tracked by attaching
// [TrackPageview] to the web group or to routes:
//
//	laravel.Options{
//		Packages: []laravel.Package{quietmetrics.New()},
//		Middleware: func(m *laravel.Middleware, cfg *config.Config) {
//			m.Web.Prepend(quietmetrics.TrackPageview{})
//		},
//	}
package quietmetrics

import (
	"context"
	"fmt"
	"html/template"
	"io"
	"maps"
	"net/http"
	"sync/atomic"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/vite"
)

const (
	defaultEndpoint = "https://quietmetrics.dev/api/v1/collect"

	// sendTimeout borne tout l'envoi, connexion et lecture comprises.
	sendTimeout = 2 * time.Second
	// maxInFlight borne les envois simultanés : au-delà, le hit est perdu en
	// silence, un point de collecte en panne ne doit rien empiler en mémoire.
	maxInFlight = 64
)

// Config is the package's settings. Each one is read from the environment
// variable it names, and [New] lets the application change it in code.
type Config struct {
	// PublicKey is the site's public key. QUIET_METRICS_PUBLIC_KEY sets it,
	// and nothing is sent while it is empty.
	PublicKey string
	// SecretKey signs every hit. QUIET_METRICS_SECRET_KEY sets it. Without
	// it, the visitor's IP address and User-Agent aren't trusted, and every
	// hit counts as one visitor: your server.
	SecretKey Secret
	// Endpoint is the collection URL. QUIET_METRICS_ENDPOINT sets it.
	Endpoint string
	// Track404 sends a "404" event besides the pageview of a tracked page
	// that wasn't found. QUIET_METRICS_TRACK_404 sets it, off by default.
	Track404 bool
	// SEOCrawl serves the proof of ownership that the Quiet Metrics SEO tab
	// needs. QUIET_METRICS_SEO_CRAWL sets it, off by default.
	SEOCrawl bool
	// OptOutMiddleware handles ?qm_ignore on every URL of the site, tracked
	// or not. QUIET_METRICS_OPT_OUT_MIDDLEWARE sets it, on by default.
	OptOutMiddleware bool
}

// Secret is a secret key. Printing, logging, or encoding one shows
// "[redacted]"; convert it to a string to read it.
type Secret string

// Format implements [fmt.Formatter] for every verb but %w and %p, which fmt
// doesn't pass on.
func (Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// MarshalText implements [encoding.TextMarshaler].
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

const redacted = "[redacted]"

// Metrics is the package. Install it with laravel.Options.Packages.
type Metrics struct {
	configure []func(cfg *Config)
	cfg       Config
	// sign garde la clé secrète dans une fermeture, nil sans clé : fmt
	// n'appelle pas Secret.Format sur un champ non exporté, et afficher
	// Metrics montrerait la clé restée dans cfg.
	sign     func(message string) string
	document string
	client   *http.Client
	slots    chan struct{}
	fake     atomic.Pointer[func(hit Hit)]
}

// New returns the package. Each configure function changes the settings that
// the package read from the environment.
func New(configure ...func(cfg *Config)) *Metrics {
	return &Metrics{
		configure: configure,
		slots:     make(chan struct{}, maxInFlight),
		client: &http.Client{
			Timeout: sendTimeout,
			// Un transport à part : celui par défaut peut être remplacé ou
			// tracé par l'application.
			Transport: &http.Transport{
				Proxy:             http.ProxyFromEnvironment,
				ForceAttemptHTTP2: true,
				IdleConnTimeout:   90 * time.Second,
				// Deux par défaut : presque chaque hit rouvrirait une connexion.
				MaxIdleConnsPerHost: maxInFlight,
				// 10 Mo par défaut, à multiplier par maxInFlight.
				MaxResponseHeaderBytes: 64 << 10,
			},
			// Suivre une redirection porterait la charge signée ailleurs.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Register installs the package in an application. It measures nothing by
// itself: the application attaches [TrackPageview] to what it tracks.
func (m *Metrics) Register(app *laravel.Registrar) error {
	env := app.Env()
	cfg := Config{
		PublicKey:        env.String("QUIET_METRICS_PUBLIC_KEY"),
		SecretKey:        Secret(env.String("QUIET_METRICS_SECRET_KEY")),
		Endpoint:         env.String("QUIET_METRICS_ENDPOINT", defaultEndpoint),
		Track404:         env.Bool("QUIET_METRICS_TRACK_404", false),
		SEOCrawl:         env.Bool("QUIET_METRICS_SEO_CRAWL", false),
		OptOutMiddleware: env.Bool("QUIET_METRICS_OPT_OUT_MIDDLEWARE", true),
	}
	for _, change := range m.configure {
		change(&cfg)
	}
	m.sign, m.document = signer(string(cfg.SecretKey)), ""
	if cfg.SEOCrawl && m.sign != nil {
		m.document = siteVerificationDocument(m.sign)
	}
	cfg.SecretKey = ""
	m.cfg = cfg

	app.Services(m)
	// Tout en dehors : hors du groupe web, les cookies ne croisent jamais
	// EncryptCookies, et la réponse vue est la réponse finale.
	app.Middleware(func(stacks *laravel.Middleware) {
		stacks.Global.Prepend(observe{m})
	})
	app.ViewFuncs(func(ctx context.Context) template.FuncMap {
		return template.FuncMap{
			"quietMetricsProof": func() template.HTML { return ProofTag(ctx) },
		}
	})

	return nil
}

// From returns the Metrics that ctx's application installed. It panics when
// the application didn't list the package in laravel.Options.Packages.
func From(ctx context.Context) *Metrics {
	return laravel.ServicesOf[*Metrics](ctx)
}

// Props are an event's properties. Only strings, booleans, and finite numbers
// are sent.
type Props map[string]any

// Visit is what a hit says about the visitor and the page. Within a request,
// it is read from the request.
type Visit struct {
	// URL is the page's absolute URL. Only its origin, its path, and its
	// utm_source, utm_medium, utm_campaign, and ref parameters are sent.
	URL string
	// Referrer is the previous page's URL. Only its origin is sent.
	Referrer  string
	IP        string
	UserAgent string
	// Language is the browser's first language, such as fr-FR.
	Language string
	// Ongoing reports whether the browser had a visit under way already.
	Ongoing bool
}

// Hit is a pageview, or an event when Event names one.
type Hit struct {
	Event string
	Props Props
	Visit Visit
}

// Event sends a custom event in the background:
//
//	quietmetrics.Event(r, "signup", quietmetrics.Props{"plan": "pro"})
//
// With a request's context, the event describes that request, and nothing is
// sent for a visitor who opted out or for an announced prefetch. Elsewhere,
// such as in a job, set the URL, or nothing is sent:
//
//	quietmetrics.Event(ctx, "renewal", nil, func(v *quietmetrics.Visit) {
//		v.URL = "https://example.com/billing"
//	})
//
// Inside a database transaction, the event waits for the commit, and a
// rollback discards it. Event never fails nor panics.
func Event(ctx context.Context, name string, props Props, configure ...func(v *Visit)) {
	defer quiet()
	if name == "" {
		return
	}

	hit := Hit{Event: name, Props: maps.Clone(props)}
	if current := currentRequest(ctx); current != nil {
		if current.optedOut || current.prefetch {
			return
		}
		hit.Visit = current.visit
	}
	for _, change := range configure {
		change(&hit.Visit)
	}

	From(ctx).send(ctx, hit, "")
}

// ProofTag returns the <script> tag that lets the browser confirm the current
// request's pageview, for renderers other than Laravel's views, which call it
// as {{quietMetricsProof}}. A request has one token, however many times the
// tag is written. ProofTag returns "" without both keys, outside a request,
// and for a visitor who opted out.
func ProofTag(ctx context.Context) template.HTML {
	current := currentRequest(ctx)
	if current == nil || current.optedOut {
		return ""
	}
	m := current.metrics
	if m.cfg.PublicKey == "" || m.sign == nil {
		return ""
	}

	return proofTag(m.cfg.Endpoint, m.cfg.PublicKey, current.proofToken(m.sign), vite.CSPNonce(ctx))
}

// Fake passes every hit to record instead of sending it, keys or no keys.
// Tests install one with quietmetricstest.New.
func (m *Metrics) Fake(record func(hit Hit)) {
	m.fake.Store(&record)
}

// send envoie le hit en arrière-plan, après la transaction en cours s'il y en
// a une.
func (m *Metrics) send(ctx context.Context, hit Hit, proof string) {
	if minimizeURL(hit.Visit.URL) == "" {
		return
	}

	fake := m.fake.Load()
	var body []byte
	if fake == nil {
		if body = encode(m.cfg.PublicKey, hit, proof, time.Now()); body == nil {
			return
		}
	}

	_ = db.AfterCommit(ctx, func(ctx context.Context) error {
		if fake != nil {
			(*fake)(hit)
			return nil
		}
		laravel.Background(ctx, func(ctx context.Context) error {
			defer quiet()
			m.post(ctx, body)

			return nil
		})

		return nil
	})
}

// quiet avale une panique : la mesure ne casse jamais l'application hôte.
func quiet() { _ = recover() }
