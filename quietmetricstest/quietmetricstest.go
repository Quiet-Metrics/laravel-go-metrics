// Package quietmetricstest replaces an application's Quiet Metrics delivery
// with a [Fake] that records pageviews and events instead of sending them:
//
//	func TestSigningUpIsMeasured(t *testing.T) {
//		client := tests.New(t)
//		metrics := quietmetricstest.New(t, client)
//
//		client.Post("/register", form).AssertRedirect("/dashboard")
//
//		metrics.AssertEventSent("signup", quietmetrics.Props{"plan": "pro"})
//	}
package quietmetricstest

import (
	"context"
	"reflect"
	"slices"
	"sync"
	"testing"

	quietmetrics "github.com/Quiet-Metrics/laravel-go-metrics"
)

// Fake records what the application asks to send, before URLs are reduced to
// what leaves the site. It is safe for concurrent use.
type Fake struct {
	t testing.TB

	mu   sync.Mutex
	hits []quietmetrics.Hit
}

// New installs a [Fake] on the application that client tests, such as a
// *laraveltest.Client, and returns it. It needs no site keys.
func New(t testing.TB, client interface{ Context() context.Context }) *Fake {
	f := &Fake{t: t}
	quietmetrics.From(client.Context()).Fake(func(hit quietmetrics.Hit) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.hits = append(f.hits, hit)
	})

	return f
}

// Hits returns every recorded pageview and event, in order.
func (f *Fake) Hits() []quietmetrics.Hit {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.hits)
}

// AssertPageviewSent fails the test unless a pageview was sent. When match
// functions are given, one pageview must satisfy all of them.
func (f *Fake) AssertPageviewSent(match ...func(visit quietmetrics.Visit) bool) {
	f.t.Helper()
	for _, hit := range f.Hits() {
		if hit.Event == "" && !slices.ContainsFunc(match, func(ok func(quietmetrics.Visit) bool) bool { return !ok(hit.Visit) }) {
			return
		}
	}
	f.t.Errorf("quietmetricstest: expected a matching pageview to be sent, but none was. Sent: %+v", f.Hits())
}

// AssertEventSent fails the test unless the event name was sent. When props
// are given, one such event must have exactly these.
func (f *Fake) AssertEventSent(name string, props ...quietmetrics.Props) {
	f.t.Helper()
	for _, hit := range f.Hits() {
		if hit.Event == name && !slices.ContainsFunc(props, func(want quietmetrics.Props) bool { return !reflect.DeepEqual(hit.Props, want) }) {
			return
		}
	}
	f.t.Errorf("quietmetricstest: expected the event %q to be sent with %v, but it wasn't. Sent: %+v", name, props, f.Hits())
}

// AssertEventNotSent fails the test if the event name was sent.
func (f *Fake) AssertEventNotSent(name string) {
	f.t.Helper()
	if slices.ContainsFunc(f.Hits(), func(hit quietmetrics.Hit) bool { return hit.Event == name }) {
		f.t.Errorf("quietmetricstest: expected the event %q not to be sent, but it was", name)
	}
}

// AssertNothingSent fails the test if any pageview or event was sent.
func (f *Fake) AssertNothingSent() {
	f.t.Helper()
	if hits := f.Hits(); len(hits) > 0 {
		f.t.Errorf("quietmetricstest: expected nothing to be sent, but %d hits were: %+v", len(hits), hits)
	}
}
