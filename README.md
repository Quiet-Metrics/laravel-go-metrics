# laravel-go-metrics

![Quiet Metrics: Laravel Go bridge](art/banner.png)

> 🇫🇷 [Version française](README.fr.md)

Laravel Go bridge for [Quiet Metrics](https://quietmetrics.dev) (QuietSystems): automatic server-side pageviews via middleware, custom events, a fake for your tests. Tracking is 100% server-side and JS-free, with no identification or tracking cookies, invisible to ad blockers.

**Laravel Go is in beta**: a 0.x version of the framework may break this package. This version was tested with `go.laravel.com` v0.7.0, on Go 1.27.

> **Advanced option.** For most sites, the [script](https://quietmetrics.dev/docs/installation) is the recommended mode: it only counts browsers that actually display the page. Server-side measurement is not stopped by any ad blocker, but it counts every page served, robots included: on a site that robots visit a lot, the figures can be heavily inflated. For pageviews, pick one or the other: with both, the same page can count twice. The script for pageviews plus events sent from the server remains a valid setup.

## Installation

```bash
go get github.com/Quiet-Metrics/laravel-go-metrics
```

List the package in `bootstrap/app.go`, then choose what is tracked:

```go
import (
	quietmetrics "github.com/Quiet-Metrics/laravel-go-metrics"
	laravel "go.laravel.com"
	"go.laravel.com/config"
)

func Options() laravel.Options {
	return laravel.Options{
		Packages: []laravel.Package{quietmetrics.New()},

		Middleware: func(m *laravel.Middleware, cfg *config.Config) {
			m.Web.Prepend(quietmetrics.TrackPageview{})
			// ... your own middleware
		},
		// ...
	}
}
```

Installing the package measures nothing by itself: only the requests that go through `TrackPageview` are counted.

## Configuration

Environment variables:

```dotenv
# Site keys, from the "Installation" panel of the Quiet Metrics dashboard.
QUIET_METRICS_PUBLIC_KEY=qm_pub_xxxx
# ESSENTIAL for server-side sending: enables signed mode (HMAC), the only
# case where the visitor IP/UA carried by your server are trusted. Without
# it, every hit would carry your server's IP: a single visitor counted.
QUIET_METRICS_SECRET_KEY=qm_sec_xxxx

# Optional, with their default values:
QUIET_METRICS_ENDPOINT=https://quietmetrics.dev/api/v1/collect
QUIET_METRICS_TRACK_404=false            # true adds a "404" event to the pageview
QUIET_METRICS_SEO_CRAWL=false            # true lets the Quiet Metrics SEO tab crawl the site
QUIET_METRICS_OPT_OUT_MIDDLEWARE=true    # false limits ?qm_ignore to tracked pages
```

Without a public key, nothing is sent: leave it empty in development and staging, or use another site's keys.

Any setting can also be changed in code, after the environment has been read:

```go
quietmetrics.New(func(cfg *quietmetrics.Config) {
	cfg.Track404 = true
})
```

**Behind a proxy or a CDN**, set `m.TrustedProxies` in `bootstrap/app.go`, as the framework asks: the visitor's IP address, the scheme and the host all follow it. There is no setting of our own.

## Usage

### Middleware: automatic pageviews

On the whole web group, as above, or only on some routes:

```go
route.Get("/pricing", pricing.Show).Middleware(quietmetrics.TrackPageview{})
```

Automatic pageviews are HTML/XHTML documents rendered in response to a `GET`, including 404/500 error pages. Redirects, empty responses (204/205), PDFs, JSON and attachments are excluded, along with AJAX, announced prefetches and opted-out visitors. A request that goes through the middleware twice counts once.

- **Inertia**: only full page loads are counted. The navigations that follow are JSON exchanges, which the server cannot tell apart from other calls. For an Inertia application, the script is the better choice.
- **Unknown addresses**: new Laravel Go applications end `routes/web.go` with a fallback that runs the web group, so their 404 pages are counted, including those of robots probing for `/wp-login.php`. To leave them out, write `route.Without(quietmetrics.TrackPageview{}).Fallback(...)`.
- **Full-page caches**: a page served by a cache in front of the application never reaches it, and is not counted.
- **Files and wrapped handlers**: an HTML file sent with `web.File`, or a page written by a wrapped `http.Handler`, is not counted: its content type is only known once the package has seen the response.

`QUIET_METRICS_TRACK_404=true` also emits a `404` event with the page path. Each one consumes quota. Enable it here or through the script's `data-404`, not both.

### Custom events

```go
// In a handler, or anything that receives the request's context.
quietmetrics.Event(r, "signup", quietmetrics.Props{"plan": "pro"})

// In a job or a command there is no current page: without a URL, nothing is sent.
quietmetrics.Event(ctx, "renewal", quietmetrics.Props{"plan": "pro"}, func(v *quietmetrics.Visit) {
	v.URL = "https://mysite.com/billing"
})
```

Properties are strings, booleans and numbers (30 keys max); anything else is dropped. Within a request, the event respects the visitor's opt-out. Within a database transaction, it waits for the commit, and a rollback discards it.

### In your tests

```go
import "github.com/Quiet-Metrics/laravel-go-metrics/quietmetricstest"

func TestSigningUpIsMeasured(t *testing.T) {
	client := tests.New(t)
	metrics := quietmetricstest.New(t, client)

	client.Post("/register", form).AssertRedirect("/dashboard")

	metrics.AssertEventSent("signup", quietmetrics.Props{"plan": "pro"})
	metrics.AssertPageviewSent()
}
```

Other assertions: `AssertEventNotSent("name")` and `AssertNothingSent()`; `Hits()` returns everything recorded. The fake needs no keys, sends nothing, and records what your application asks for, before the minimization applied when sending.

## Opting out of measurement

A visitor can ask to stop being counted, with no account and without writing to anyone:

```
https://mysite.com/?qm_ignore=1     stop being counted
https://mysite.com/?qm_ignore=0     be counted again
```

The marker is a **first-party cookie of your own site**, named `qm_ignore` with the value `1` (`path=/`, `samesite=lax`, `secure` over https, five years). It can be set from **any URL** the application answers, not only from the pages you track. Nothing to wire. It holds no identifier (its value is the same for everyone), it is never transmitted to Quiet Metrics, and it exists only to stop measurement. The JavaScript tracker reads the same cookie: one visit covers both tracking modes.

## Visit continuity

When the visitor fingerprint changes mid-visit (4G, then wifi), the same person would otherwise be counted as two unique visitors on the same day. A second **first-party cookie of your own site** closes that gap: `qm_visit`, value `1` (`path=/`, `samesite=lax`, `secure` over https), on a sliding ten-minute window pushed back by every measured page.

Its value is the same for everyone, so it identifies nobody. It is never written to someone who opted out, nor when nothing is measured. Both cookies stay out of Laravel's cookie encryption, since the JavaScript tracker has to read them; your own `EncryptCookies` settings are left alone.

Note for cached sites: a measured response carries a `Set-Cookie` header, which some reverse proxies and CDNs treat as a reason not to store it.

## Render proof (optional)

Server-side measurement counts every page the server sends, robots included. To see how many of those pages a real browser loaded, call the helper in the `<head>` of your layout or your Inertia root view (`resources/views/app.html`), on tracked pages:

```html
{{quietMetricsProof}}
```

It writes a `<script>` tag with a one-time token; the server pageview carries the same token, and the browser sends it back when it loads the page. The dashboard then shows the pageviews **confirmed by the browser**. It needs the secret key; without it, or for a visitor who opted out, it writes nothing. No cookie, nothing stored in the browser. With another template engine, `quietmetrics.ProofTag(ctx)` returns the same tag.

It is a floor, not a count of people: a visitor whose browser blocks the message is not confirmed, and a robot that runs JavaScript is. The usual figures do not change. If the site sets a Content-Security-Policy, the tag carries the nonce given to `vite.WithCSPNonce`; without a nonce, allow the service in `script-src`. If the policy limits `connect-src`, allow it there too.

## SEO crawl

The SEO tab of Quiet Metrics only crawls a site that proves it belongs to the account that declared it. With a secret key and `QUIET_METRICS_SEO_CRAWL=true`, the package serves that proof at `/.well-known/quietmetrics.json`, to `GET` and `HEAD` only, with `Cache-Control: no-store`. The document holds an HMAC-SHA256 computed with your secret key, never the key itself.

Off by default: the path then belongs to your application.

## How it works

The package installs one global middleware, outermost, which reads the cookies as the browser sent them and sees the final response. The hit leaves in the framework's background work, after the response: the page never waits, and a graceful shutdown lets the sends in progress finish. A send lasts two seconds at most, follows no redirect, and beyond 64 at once, hits are dropped rather than piled up. Every failure is silent, except for a `debug` log line that never holds the keys.

Only what the platform reads is sent: the page address reduced to its origin, its path and the `utm_source`, `utm_medium`, `utm_campaign` and `ref` parameters; the referrer reduced to its origin; the visitor's IP address, User-Agent and language.

## Tests

```bash
go test -race ./...
```

The suite runs a real Laravel Go application against a local collection server, and replays the values computed by the [PHP client](https://github.com/Quiet-Metrics/php-metrics) (`testdata/contract.json`).

## Security

Found a flaw? Report it privately: see [SECURITY.md](SECURITY.md).

## License

MIT. A [QuietSystems](https://quietsystems.dev) product for [Quiet Metrics](https://quietmetrics.dev).
