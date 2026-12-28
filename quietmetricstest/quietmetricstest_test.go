package quietmetricstest_test

import (
	"context"
	"testing"

	quietmetrics "github.com/Quiet-Metrics/laravel-go-metrics"
	"github.com/Quiet-Metrics/laravel-go-metrics/quietmetricstest"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// recorder retient l'échec au lieu de faire échouer le vrai test.
type recorder struct {
	testing.TB
	failed bool
}

func (r *recorder) Helper()               {}
func (r *recorder) Errorf(string, ...any) { r.failed = true }

func TestFake(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{quietmetrics.New()},
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			route.Get("/register", func(r *web.Request) *web.Response {
				quietmetrics.Event(r, "signup", quietmetrics.Props{"plan": "pro", "seats": 3})

				return web.HTML("Welcome")
			}).Middleware(quietmetrics.TrackPageview{})
		}},
	})
	report := &recorder{TB: t}
	fake := quietmetricstest.New(report, client)

	expect := func(what string, failed bool, assert func()) {
		t.Helper()
		report.failed = false
		if assert(); report.failed != failed {
			t.Errorf("%s: failed = %t", what, report.failed)
		}
	}
	onRegister := func(v quietmetrics.Visit) bool { return v.URL == "http://example.com/register?a=1" }
	never := func(quietmetrics.Visit) bool { return false }

	expect("nothing yet", false, func() { fake.AssertNothingSent() })
	expect("no pageview yet", true, func() { fake.AssertPageviewSent() })

	client.Get("/register?a=1").AssertOK()

	expect("a pageview", false, func() { fake.AssertPageviewSent() })
	expect("a matching pageview", false, func() { fake.AssertPageviewSent(onRegister) })
	expect("no matching pageview", true, func() { fake.AssertPageviewSent(onRegister, never) })
	expect("an event", false, func() { fake.AssertEventSent("signup") })
	expect("its props", false, func() { fake.AssertEventSent("signup", quietmetrics.Props{"plan": "pro", "seats": 3}) })
	expect("other props", true, func() { fake.AssertEventSent("signup", quietmetrics.Props{"plan": "pro"}) })
	expect("another event", true, func() { fake.AssertEventSent("login") })
	expect("not sent", false, func() { fake.AssertEventNotSent("login") })
	expect("sent after all", true, func() { fake.AssertEventNotSent("signup") })
	expect("something sent", true, func() { fake.AssertNothingSent() })
	if hits := fake.Hits(); len(hits) != 2 {
		t.Errorf("got %+v", hits)
	}
}

func TestAnEventThatWouldNotBeSentIsNotRecorded(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{quietmetrics.New()}})
	fake := quietmetricstest.New(t, client)
	var ctx context.Context = client.Context()
	quietmetrics.Event(ctx, "no-url", nil)
	fake.AssertNothingSent()
}
