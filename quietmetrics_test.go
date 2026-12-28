package quietmetrics_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	quietmetrics "github.com/Quiet-Metrics/laravel-go-metrics"
	"github.com/Quiet-Metrics/laravel-go-metrics/quietmetricstest"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/middleware"
	"go.laravel.com/vite"
)

func TestATrackedPageSendsASignedPageview(t *testing.T) {
	collect := newCollector(t)
	client := newApp(t, collect.URL)

	client.WithIP("203.0.113.7").
		WithHeader("User-Agent", "Firefox").
		WithHeader("Accept-Language", "fr-FR-x-long, en;q=0.8").
		WithHeader("Referer", "https://www.google.com/search?q=secret").
		Get("/pricing/pro?utm_source=letter&token=abc").AssertOK()

	hit := collect.one(t)
	if ts := hit["ts"].(float64); time.Since(time.Unix(int64(ts), 0)).Abs() > time.Minute {
		t.Errorf("ts = %v", ts)
	}
	delete(hit, "ts")
	want := map[string]any{
		"k": publicKey, "t": "pageview", "u": "http://example.com/pricing/pro?utm_source=letter",
		"r": "https://www.google.com/", "l": "fr-FR", "ip": "203.0.113.7", "ua": "Firefox",
	}
	if fmt.Sprint(hit) != fmt.Sprint(want) {
		t.Errorf("got  %v\nwant %v", hit, want)
	}
}

func TestInstallingThePackageMeasuresNothingByItself(t *testing.T) {
	collect := newCollector(t)
	res := newApp(t, collect.URL).Get("/untracked").AssertOK()

	collect.none(t, "untracked page")
	if cookies := res.Header.Values("Set-Cookie"); len(cookies) != 0 {
		t.Errorf("got the cookies %v", cookies)
	}
}

func TestAPageTrackedTwiceCountsOnce(t *testing.T) {
	collect := newCollector(t)
	newApp(t, collect.URL).Get("/twice").AssertOK()
	collect.one(t)
}

func TestWhatIsNotAPageviewIsNotMeasured(t *testing.T) {
	collect := newCollector(t)
	client := newApp(t, collect.URL).WithoutRedirects()

	for name, send := range map[string]func() *http.Header{
		"json":         func() *http.Header { return &client.Get("/json").Header },
		"redirect":     func() *http.Header { return &client.Get("/redirect").Header },
		"empty":        func() *http.Header { return &client.Get("/empty").Header },
		"download":     func() *http.Header { return &client.Get("/download").Header },
		"head":         func() *http.Header { return &client.Head("/").Header },
		"post":         func() *http.Header { return &client.Post("/form", nil).Header },
		"expects json": func() *http.Header { return &client.WithHeader("Accept", "application/json").Get("/").Header },
		"ajax": func() *http.Header {
			return &client.WithHeader("X-Requested-With", "XMLHttpRequest").WithHeader("Accept", "text/html").Get("/").Header
		},
		"sec-purpose":   func() *http.Header { return &client.WithHeader("Sec-Purpose", "prefetch;prerender").Get("/").Header },
		"purpose":       func() *http.Header { return &client.WithHeader("Purpose", "prefetch").Get("/").Header },
		"x-moz":         func() *http.Header { return &client.WithHeader("X-Moz", "prefetch").Get("/").Header },
		"opt-out":       func() *http.Header { return &client.WithCookie("qm_ignore", "1").Get("/").Header },
		"opt-out query": func() *http.Header { return &client.NewBrowser().Get("/?qm_ignore=1").Header },
	} {
		header := send()
		collect.none(t, name)
		if cookies := strings.Join(header.Values("Set-Cookie"), "\n"); strings.Contains(cookies, "qm_visit") {
			t.Errorf("%s: the visit cookie was set", name)
		}
	}
}

func TestErrorPagesCountAndA404EventIsOptional(t *testing.T) {
	collect := newCollector(t)
	client := newApp(t, collect.URL)
	client.Get("/missing/a%20b").AssertStatus(http.StatusNotFound)
	if hit := collect.one(t); hit["u"] != "http://example.com/missing/a%20b" {
		t.Errorf("u = %v", hit["u"])
	}
	client.Get("/boom").AssertStatus(http.StatusInternalServerError)
	collect.one(t)
	client.Get("/slow").AssertStatus(http.StatusServiceUnavailable)
	collect.one(t)

	client = newApp(t, collect.URL, env("QUIET_METRICS_TRACK_404", "true"))
	client.WithCookie("qm_visit", "1").Get("/missing/a%20b?token=x")
	hits := collect.take()
	if len(hits) != 2 {
		t.Fatalf("got %v, want a pageview and an event", hits)
	}
	for _, hit := range hits {
		if hit["c"] != 1.0 {
			t.Errorf("%v isn't in the ongoing visit", hit)
		}
		if hit["t"] == "event" && (hit["n"] != "404" || fmt.Sprint(hit["p"]) != "map[path:/missing/a%20b]") {
			t.Errorf("got the event %v", hit)
		}
	}
	client.Get("/")
	collect.one(t)
}

func TestOptingOutWorksOnAnyURL(t *testing.T) {
	collect := newCollector(t)
	client := newApp(t, collect.URL, env("SESSION_DOMAIN", ".example.com"))

	for _, path := range []string{"/", "/untracked", "/json", "/redirect"} {
		res := client.NewBrowser().WithoutRedirects().Get(path + "?qm_ignore=1")
		if got := cookie(res.Header, "qm_ignore"); got != "qm_ignore=1; Path=/; Max-Age=157680000; SameSite=Lax" {
			t.Errorf("%s: got the cookie %q", path, got)
		}
	}
	res := client.Get("/untracked?qm_ignore=0")
	if got := cookie(res.Header, "qm_ignore"); got != "qm_ignore=; Path=/; Max-Age=0; SameSite=Lax" {
		t.Errorf("got the cookie %q", got)
	}
	for _, query := range []string{"", "?qm_ignore=", "?qm_ignore=2", "?qm_ignore=1&qm_ignore=2", "?qm_ignore[]=1", "?qm_ignore=%zz"} {
		if got := cookie(client.Get("/"+query).Header, "qm_ignore"); got != "" {
			t.Errorf("%q: got the cookie %q", query, got)
		}
	}
	collect.take()

	client.Get("/?qm_ignore=2&qm_ignore=1")
	client.Get("/")
	collect.none(t, "a browser that opted out")
	client.Get("/?qm_ignore=0")
	collect.one(t)
	client.Get("/")
	collect.one(t)
}

func TestTheOptOutOptionLeavesTrackedPagesTheirMarker(t *testing.T) {
	client := newApp(t, newCollector(t).URL, env("QUIET_METRICS_OPT_OUT_MIDDLEWARE", "false"))
	if got := cookie(client.Get("/untracked?qm_ignore=1").Header, "qm_ignore"); got != "" {
		t.Errorf("got the cookie %q", got)
	}
	if got := cookie(client.Get("/?qm_ignore=1").Header, "qm_ignore"); got == "" {
		t.Error("a tracked page didn't set the marker")
	}
}

func TestTheVisitCookieStaysReadableAndReportsTheVisitUnderWay(t *testing.T) {
	collect := newCollector(t)
	// L'application règle ses propres exceptions, le paquet n'y touche pas.
	client := newApp(t, collect.URL, env("SESSION_DOMAIN", ".example.com"), laraveltest.OptionFunc(func(_ testing.TB, o *laravel.Options) {
		track := o.Middleware
		o.Middleware = func(m *laravel.Middleware, cfg *config.Config) {
			track(m, cfg)
			m.Replace(middleware.EncryptCookies{Except: []string{"theme"}})
		}
	}))

	res := client.Get("/")
	if got := cookie(res.Header, "qm_visit"); got != "qm_visit=1; Path=/; Max-Age=600; SameSite=Lax" {
		t.Errorf("got the cookie %q", got)
	}
	if hit := collect.one(t); hit["c"] != nil {
		t.Errorf("the first page reports a visit under way: %v", hit)
	}

	// La vraie requête d'un navigateur : aucun cookie déclaré « en clair ».
	second := httptest.NewRequest(http.MethodGet, "/", nil)
	second.Header.Set("Cookie", "qm_visit=1")
	client.NewBrowser().Do(second)
	if hit := collect.one(t); hit["c"] != 1.0 {
		t.Errorf("the second page doesn't report the visit: %v", hit)
	}
}

func TestSchemeHostAndIPFollowTheTrustedProxies(t *testing.T) {
	collect := newCollector(t)
	client := newApp(t, collect.URL).
		WithHeader("X-Forwarded-For", "203.0.113.9").WithHeader("X-Forwarded-Proto", "https").WithHeader("X-Forwarded-Host", "site.fr")

	res := client.WithIP("10.0.0.1").Get("/?qm_ignore=0")
	if hit := collect.one(t); hit["u"] != "https://site.fr/" || hit["ip"] != "203.0.113.9" {
		t.Errorf("trusted proxy: got %v", hit)
	}
	for _, name := range []string{"qm_visit", "qm_ignore"} {
		if got := cookie(res.Header, name); !strings.Contains(got, "; Secure") {
			t.Errorf("got the cookie %q over https", got)
		}
	}

	client.WithIP("198.51.100.1").Get("/")
	if hit := collect.one(t); hit["u"] != "http://example.com/" || hit["ip"] != "198.51.100.1" {
		t.Errorf("unknown proxy: got %v", hit)
	}
}

func TestInvalidUTF8NeverBreaksTheHit(t *testing.T) {
	collect := newCollector(t)
	newApp(t, collect.URL).
		WithHeader("User-Agent", "Fire\xfffox").WithHeader("Referer", "https://a.fr/\xff").WithHeader("Accept-Language", "\xfffr").
		Get("/pricing/%ff?ref=a%ffb").AssertOK()

	hit := collect.one(t)
	if hit["ua"] != "Firefox" || hit["r"] != "https://a.fr/" || hit["l"] != "fr" || hit["u"] != "http://example.com/pricing/%ff?ref=a%ffb" {
		t.Errorf("got %v", hit)
	}
}

func TestSiteVerification(t *testing.T) {
	const path = "/.well-known/quietmetrics.json"
	on := env("QUIET_METRICS_SEO_CRAWL", "true")
	client := newApp(t, newCollector(t).URL, on)

	res := client.Get(path).AssertOK()
	if !regexp.MustCompile(`^\{"site_verification":\["[0-9a-f]{64}"\]\}$`).MatchString(res.Body) ||
		res.Header.Get("Content-Type") != "application/json" || res.Header.Get("Cache-Control") != "no-store" || len(res.Header.Values("Set-Cookie")) != 0 {
		t.Errorf("got %s %v", res.Body, res.Header)
	}
	if head := client.Head(path).AssertOK(); head.Body != "" {
		t.Errorf("HEAD answered with %q", head.Body)
	}
	client.Post(path, nil).AssertStatus(http.StatusNotFound)
	client.Get(path + "x").AssertStatus(http.StatusNotFound)

	newApp(t, "", nil...).Get(path).AssertStatus(http.StatusNotFound)
	newApp(t, "", on, env("QUIET_METRICS_SECRET_KEY", "")).Get(path).AssertStatus(http.StatusNotFound)
}

func TestThePageviewCarriesTheProofWrittenInThePage(t *testing.T) {
	collect := newCollector(t)
	client := newApp(t, collect.URL)
	tag := regexp.MustCompile(`^<script defer src="` + collect.URL + `/qm\.js" data-site="qm_pub_test" data-mode="confirm" data-proof="(\d+\.[0-9a-f]{16}\.[0-9a-f]{32})"></script>$`)

	var tokens []string
	for range 2 {
		first, second, _ := strings.Cut(client.Get("/proof").AssertOK().Body, "|")
		found := tag.FindStringSubmatch(first)
		if found == nil || first != second {
			t.Fatalf("got the tags %s and %s", first, second)
		}
		if hit := collect.one(t); hit["pr"] != found[1] {
			t.Errorf("the pageview carries %v, the page %s", hit["pr"], found[1])
		}
		tokens = append(tokens, found[1])
	}
	if tokens[0] == tokens[1] {
		t.Error("two requests share a token")
	}

	withNonce := client.WithContext(func(ctx context.Context) context.Context { return vite.WithCSPNonce(ctx, `n0"nce`) })
	if body := withNonce.Get("/proof").Body; strings.Count(body, `" nonce="n0&#34;nce"></script>`) != 2 {
		t.Errorf("the tag doesn't carry the CSP nonce: %s", body)
	}
	collect.take()

	client.Get("/")
	if hit := collect.one(t); hit["pr"] != nil {
		t.Errorf("a page without the tag carries a token: %v", hit)
	}
	for name, body := range map[string]string{
		"opted out":     client.NewBrowser().WithCookie("qm_ignore", "1").Get("/proof").Body,
		"opting out":    client.NewBrowser().Get("/proof?qm_ignore=1").Body,
		"no secret key": newApp(t, collect.URL, env("QUIET_METRICS_SECRET_KEY", "", "QUIET_METRICS_PUBLIC_KEY", "")).Get("/proof").Body,
		"no public key": newApp(t, collect.URL, env("QUIET_METRICS_PUBLIC_KEY", "")).Get("/proof").Body,
	} {
		if body != "|" {
			t.Errorf("%s: got %s", name, body)
		}
	}
	if got := quietmetrics.ProofTag(client.Context()); got != "" {
		t.Errorf("outside a request: got %s", got)
	}
}

func TestAnEventTakesItsContextFromTheRequest(t *testing.T) {
	collect := newCollector(t)
	client := newApp(t, collect.URL).WithIP("203.0.113.7").WithHeader("User-Agent", "Firefox")

	browser := httptest.NewRequest(http.MethodGet, "/event?ref=x&token=y", nil)
	browser.Header.Set("Cookie", "qm_visit=1")
	client.Do(browser)
	hit := collect.one(t)
	if hit["t"] != "event" || hit["n"] != "signup" || fmt.Sprint(hit["p"]) != "map[plan:pro]" || hit["c"] != 1.0 ||
		hit["u"] != "http://example.com/event?ref=x" || hit["ip"] != "203.0.113.7" || hit["ua"] != "Firefox" {
		t.Errorf("got %v", hit)
	}

	client.WithCookie("qm_ignore", "1").Get("/event")
	collect.none(t, "an opted-out visitor's event")
	client.WithHeader("Sec-Purpose", "prefetch").Get("/event")
	collect.none(t, "a prefetch's event")
}

func TestAnEventOutsideARequestNeedsAURL(t *testing.T) {
	collect := newCollector(t)
	client := newApp(t, collect.URL)
	at := func(v *quietmetrics.Visit) { v.URL = "https://site.fr/billing"; v.IP = "203.0.113.7" }

	quietmetrics.Event(client.Context(), "no-url", nil)
	quietmetrics.Event(client.Context(), "", nil, at)
	quietmetrics.Event(context.Background(), "no-application", nil, at)
	quietmetrics.Event(client.Context(), "panic", nil, func(*quietmetrics.Visit) { panic("boom") })
	quietmetrics.Event(client.Context(), "renewal", nil, at)

	eventually(t, func() bool { return collect.count() > 0 })
	if hit := collect.one(t); hit["n"] != "renewal" || hit["u"] != "https://site.fr/billing" || hit["ip"] != "203.0.113.7" {
		t.Errorf("got %v", hit)
	}
}

func TestAnEventFollowsItsTransaction(t *testing.T) {
	client := newApp(t, "http://127.0.0.1:1", env("DATABASE_URL", "sqlite::memory:"), laraveltest.OptionFunc(func(_ testing.TB, o *laravel.Options) {
		o.Drivers = []db.Driver{sqlite.Driver}
	}))
	metrics := quietmetricstest.New(t, client)
	at := func(v *quietmetrics.Visit) { v.URL = "https://site.fr" }

	rollback := errors.New("rollback")
	if err := db.Transaction(client.Context(), func(ctx context.Context) error {
		quietmetrics.Event(ctx, "order", nil, at)
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	metrics.AssertNothingSent()

	if err := db.Transaction(client.Context(), func(ctx context.Context) error {
		quietmetrics.Event(ctx, "order", nil, at)
		metrics.AssertNothingSent()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	metrics.AssertEventSent("order")
}

func TestNothingIsSentWithoutAPublicKey(t *testing.T) {
	collect := newCollector(t)
	client := newApp(t, collect.URL, env("QUIET_METRICS_PUBLIC_KEY", ""))
	client.Get("/").AssertOK()
	client.Get("/event").AssertOK()
	collect.none(t, "no public key")
}

func TestWithoutASecretKeyHitsAreNotSigned(t *testing.T) {
	signed := make(chan bool, 1)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		signed <- r.Header.Get("X-QM-Signature") != "" || r.Header.Get("X-QM-Timestamp") != ""
	}))
	defer server.Close()
	newApp(t, server.URL, env("QUIET_METRICS_SECRET_KEY", "")).Get("/").AssertOK()
	if <-signed {
		t.Error("the hit is signed with an empty key")
	}
}

func TestTheApplicationOverridesTheEnvironmentInCode(t *testing.T) {
	collect := newCollector(t)
	var read quietmetrics.Config
	client := laraveltest.New(t, options(func(cfg *quietmetrics.Config) {
		read = *cfg
		cfg.PublicKey, cfg.SecretKey, cfg.Endpoint = publicKey, secretKey, collect.URL
	}), env("QUIET_METRICS_PUBLIC_KEY", "", "QUIET_METRICS_SECRET_KEY", "", "QUIET_METRICS_ENDPOINT", ""))

	if want := (quietmetrics.Config{Endpoint: "https://quietmetrics.dev/api/v1/collect", OptOutMiddleware: true}); read != want {
		t.Errorf("the defaults are %+v", read)
	}
	client.Get("/").AssertOK()
	collect.one(t)
}

func TestARedirectIsNeverFollowed(t *testing.T) {
	elsewhere := newCollector(t)
	server := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusPermanentRedirect))
	defer server.Close()
	newApp(t, server.URL).Get("/").AssertOK()
	elsewhere.none(t, "redirected hit")
}

func TestAFailingEndpointNeverReachesTheApplication(t *testing.T) {
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
	defer broken.Close()
	for _, endpoint := range []string{"http://127.0.0.1:1", "::not a url", broken.URL} {
		client := newApp(t, endpoint)
		client.Get("/").AssertOK()
		client.Get("/event").AssertOK()
		client.AssertNothingReported()
	}
}

// Un vrai serveur et un point de collecte muet : la page n'attend pas, les
// envois simultanés sont bornés, et l'arrêt attend ceux qui sont partis.
func TestASilentEndpointDelaysNothingAndPilesNothingUp(t *testing.T) {
	var received atomic.Int32
	// La fermeture du contexte libère le point de collecte même si le test
	// échoue, sans quoi silent.Close attendrait toujours.
	silence, release := context.WithCancel(context.Background())
	silent := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		received.Add(1)
		<-silence.Done()
	}))
	defer silent.Close()
	defer release()

	o := options(func(cfg *quietmetrics.Config) { cfg.PublicKey, cfg.Endpoint = publicKey, silent.URL })
	o.Env, o.Config, o.Logger = config.NewEnv(nil), laraveltest.Config(), slog.New(slog.DiscardHandler)
	app, err := laravel.New(o)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	server := httptest.NewServer(app)
	defer server.Close()

	started := time.Now()
	for range 100 {
		res, err := http.Get(server.URL + "/")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
	if elapsed := time.Since(started); elapsed > 1500*time.Millisecond {
		t.Errorf("100 pages took %s", elapsed)
	}

	eventually(t, func() bool { return received.Load() == 64 })
	release()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := app.WaitBackground(ctx); err != nil {
		t.Error(err)
	}
	if got := received.Load(); got != 64 {
		t.Errorf("%d hits were in flight, want 64", got)
	}
}

func TestASendGivesUpAfterTwoSeconds(t *testing.T) {
	release := make(chan struct{})
	silent := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer silent.Close()
	defer close(release)

	started := time.Now()
	newApp(t, silent.URL).Get("/").AssertOK()
	if elapsed := time.Since(started); elapsed < 1900*time.Millisecond || elapsed > 3*time.Second {
		t.Errorf("the send ended after %s", elapsed)
	}
}

func TestTheSecretKeyIsNeverPrinted(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(logger)
	var cfg quietmetrics.Config
	metrics := quietmetrics.New(func(c *quietmetrics.Config) {
		c.PublicKey, c.SecretKey, c.Endpoint = publicKey, secretKey, "http://127.0.0.1:1"
		cfg = *c
	})
	o := options()
	o.Packages, o.Logger = []laravel.Package{metrics}, logger
	client := laraveltest.New(t, o)
	client.Get("/").AssertOK()

	if !strings.Contains(logs.String(), "a hit wasn't delivered") {
		t.Errorf("the failure left no debug line:\n%s", logs.String())
	}
	for _, value := range []any{cfg, &cfg, cfg.SecretKey, metrics, *client, struct{ M *quietmetrics.Metrics }{metrics}, struct{ m *quietmetrics.Metrics }{metrics}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			fmt.Fprintf(&logs, verb, value)
		}
		logger.Info("value", "value", value)
		slog.New(slog.NewJSONHandler(&logs, nil)).Info("value", "value", value)
		encoded, _ := json.Marshal(value)
		logs.Write(encoded)
	}
	if strings.Contains(logs.String(), secretKey) || strings.Contains(logs.String(), fmt.Sprintf("%x", secretKey)) {
		t.Error("the secret key was printed")
	}
	if cfg.SecretKey != secretKey || !strings.Contains(fmt.Sprint(cfg), "[redacted]") {
		t.Errorf("got %v", cfg)
	}
}

func (c *collector) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(c.hits)
}

func eventually(t testing.TB, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still waiting after 5 seconds")
		}
	}
}

// cookie rend l'en-tête Set-Cookie de name, ou "".
func cookie(header http.Header, name string) string {
	for _, line := range header.Values("Set-Cookie") {
		if strings.HasPrefix(line, name+"=") {
			return line
		}
	}

	return ""
}
