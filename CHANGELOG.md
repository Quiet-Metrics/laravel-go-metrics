# Changelog

All notable changes to `github.com/Quiet-Metrics/laravel-go-metrics` are documented here.
Format: [Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versioning: [SemVer](https://semver.org).

## [0.1.1] - 2026-12-29

### Added
- **A security policy** ([SECURITY.md](SECURITY.md)): how to report a flaw privately.

No change in the code: upgrading is safe and changes nothing in what is sent or counted.

## [0.1.0] - 2026-12-28

First release, for the Laravel Go beta. Tested with `go.laravel.com` v0.7.0 and Go 1.27.

### Added
- `TrackPageview` middleware: signed server-side pageviews, sent in the background once the response has left. Only HTML pages rendered in response to a `GET` count, error pages included.
- `quietmetrics.Event()`: custom events from a request, a job or a command. Within a database transaction, an event waits for the commit.
- `QUIET_METRICS_TRACK_404`: a `404` event besides the pageview, off by default.
- Opt-out marker (`?qm_ignore=1` and `?qm_ignore=0`) on every URL of the site, tracked or not.
- Visit continuity with the `qm_visit` cookie, shared with the JavaScript tracker and never encrypted.
- Render proof: `{{quietMetricsProof}}` in a view, or `quietmetrics.ProofTag()`. The tag carries the request's CSP nonce when there is one.
- SEO crawl: the site ownership proof at `/.well-known/quietmetrics.json`, off by default (`QUIET_METRICS_SEO_CRAWL`).
- `quietmetricstest`: a fake that records pageviews and events in your tests.
