package quietmetrics

import (
	"encoding/json/v2"
	"math"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func value(text *string) string {
	if text == nil {
		return ""
	}

	return *text
}

// Chaque vecteur vient du client PHP : le pont doit rendre les mêmes valeurs.
func TestContractVectors(t *testing.T) {
	type rewrite struct {
		In  string
		Out *string
	}
	var contract struct {
		Constants struct {
			OptOutMarker         string   `json:"opt_out_marker"`
			OptOutLifetime       int      `json:"opt_out_lifetime"`
			VisitMarker          string   `json:"visit_marker"`
			VisitLifetime        int      `json:"visit_lifetime"`
			ForwardedQueryParams []string `json:"forwarded_query_params"`
			SiteVerificationPath string   `json:"site_verification_path"`
			DefaultEndpoint      string   `json:"default_endpoint"`
		}
		MinimizeURL        []rewrite `json:"minimize_url"`
		MinimizeReferrer   []rewrite `json:"minimize_referrer"`
		IsHTMLPageResponse []struct {
			Method      string
			Status      int
			ContentType *string `json:"content_type"`
			Disposition *string
			Out         bool
		} `json:"is_html_page_response"`
		AnnouncesPrefetch []struct {
			In  *string
			Out bool
		} `json:"announces_prefetch"`
		OptOutSignal []struct {
			In  *string
			Out *bool
		} `json:"opt_out_signal"`
		Signature        struct{ Secret, Timestamp, Body, Out string }
		SiteVerification struct{ Secret, Out string } `json:"site_verification"`
		Proof            struct {
			Secret, Timestamp, Nonce, Token, Tag string
			PublicKey                            string `json:"public_key"`
		}
	}
	file, err := os.ReadFile("testdata/contract.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(file, &contract, json.MatchCaseInsensitiveNames(true)); err != nil {
		t.Fatal(err)
	}
	// Un groupe renommé dans le fichier passerait sinon sans être joué.
	for name, count := range map[string]int{
		"minimize_url": len(contract.MinimizeURL), "minimize_referrer": len(contract.MinimizeReferrer),
		"is_html_page_response": len(contract.IsHTMLPageResponse), "announces_prefetch": len(contract.AnnouncesPrefetch),
		"opt_out_signal": len(contract.OptOutSignal),
	} {
		if count == 0 {
			t.Errorf("no %s vector was read", name)
		}
	}

	c := contract.Constants
	if c.OptOutMarker != optOutMarker || c.OptOutLifetime != optOutLifetime || c.VisitMarker != visitMarker ||
		c.VisitLifetime != visitLifetime || !slices.Equal(c.ForwardedQueryParams, forwardedQueryParams) ||
		c.SiteVerificationPath != siteVerificationPath || c.DefaultEndpoint != defaultEndpoint {
		t.Errorf("the constants differ from the contract: %+v", c)
	}
	for _, v := range contract.MinimizeURL {
		if got := minimizeURL(v.In); got != value(v.Out) {
			t.Errorf("minimizeURL(%q) = %q, want %q", v.In, got, value(v.Out))
		}
	}
	for _, v := range contract.MinimizeReferrer {
		if got := minimizeReferrer(v.In); got != value(v.Out) {
			t.Errorf("minimizeReferrer(%q) = %q, want %q", v.In, got, value(v.Out))
		}
	}
	for _, v := range contract.IsHTMLPageResponse {
		if got := isHTMLPageResponse(v.Method, v.Status, value(v.ContentType), value(v.Disposition)); got != v.Out {
			t.Errorf("isHTMLPageResponse(%s %d %q %q) = %t", v.Method, v.Status, value(v.ContentType), value(v.Disposition), got)
		}
	}
	for _, v := range contract.AnnouncesPrefetch {
		if got := announcesPrefetch(value(v.In)); got != v.Out {
			t.Errorf("announcesPrefetch(%q) = %t", value(v.In), got)
		}
	}
	for _, v := range contract.OptOutSignal {
		optOut, asked := optOutSignal(value(v.In))
		if asked != (v.Out != nil) || v.Out != nil && optOut != *v.Out {
			t.Errorf("optOutSignal(%q) = %t, %t", value(v.In), optOut, asked)
		}
	}
	if s := contract.Signature; s.Out == "" || signer(s.Secret)(s.Timestamp+"."+s.Body) != s.Out {
		t.Error("the signature differs from the contract")
	}
	if v := contract.SiteVerification; v.Out == "" || siteVerificationDocument(signer(v.Secret)) != v.Out {
		t.Error("the site verification document differs from the contract")
	}
	p := contract.Proof
	if p.Token == "" || proofToken(p.Timestamp, p.Nonce, signer(p.Secret)) != p.Token {
		t.Error("the proof token differs from the contract")
	}
	if got := string(proofTag(defaultEndpoint, p.PublicKey, p.Token, "")); got != p.Tag {
		t.Errorf("proofTag = %s, want %s", got, p.Tag)
	}
}

func TestEncodeDropsWhatThePlatformRefuses(t *testing.T) {
	type plan string
	now := time.Unix(1798459200, 0)
	body := string(encode("pub", Hit{
		Event: strings.Repeat("é", 130) + "\xff",
		Props: Props{
			"text": "a\xffb", "plan": plan("pro"), "yes": true, "int": 49, "delay": time.Second, "uint": uint8(3), "float": 1.5,
			"nan": math.NaN(), "inf": math.Inf(-1), "nil": nil, "list": []int{1}, "map": map[string]int{}, "k\xff": 1,
		},
		Visit: Visit{URL: "https://a.fr/caf\xe9", UserAgent: "ua\xff<b>", Referrer: "https://b.fr/100%", Language: "fr\xff-FR-x"},
	}, "", now))

	if !utf8.ValidString(body) {
		t.Errorf("the body isn't valid UTF-8: %q", body)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if name := got["n"].(string); name != strings.Repeat("é", 120) {
		t.Errorf("n has %d characters", utf8.RuneCountInString(name))
	}
	props, _ := json.Marshal(got["p"], json.Deterministic(true))
	if want := `{"delay":1000000000,"float":1.5,"int":49,"k":1,"plan":"pro","text":"ab","uint":3,"yes":true}`; string(props) != want {
		t.Errorf("p = %s, want %s", props, want)
	}
	for key, want := range map[string]any{"u": "https://a.fr/caf", "ua": "ua<b>", "r": "https://b.fr/", "l": "fr-FR", "t": "event", "ts": 1798459200.0} {
		if got[key] != want {
			t.Errorf("%s = %v, want %v", key, got[key], want)
		}
	}
}

func TestEncodeOmitsEmptyValues(t *testing.T) {
	body := encode("pub", Hit{Visit: Visit{URL: "https://a.fr"}}, "", time.Unix(5, 0))
	if want := `{"k":"pub","t":"pageview","u":"https://a.fr/","ts":5}`; string(body) != want {
		t.Errorf("got %s, want %s", body, want)
	}
	body = encode("pub", Hit{Event: "e", Props: Props{"nil": nil}, Visit: Visit{URL: "https://a.fr"}}, "", time.Unix(5, 0))
	if want := `{"k":"pub","t":"event","n":"e","u":"https://a.fr/","ts":5}`; string(body) != want {
		t.Errorf("got %s, want %s", body, want)
	}
}

func TestEncodeSendsNothingWithoutKeyOrURLOrOverTheLimit(t *testing.T) {
	at := func(ua int) Hit {
		return Hit{Visit: Visit{URL: "https://a.fr", UserAgent: strings.Repeat("a", ua)}}
	}
	overhead := len(encode("pub", at(1), "", time.Unix(5, 0))) - 1
	if got := encode("pub", at(maxBodyLength-overhead), "", time.Unix(5, 0)); len(got) != 4096 {
		t.Errorf("a body of 4096 bytes is sent, got %d", len(got))
	}
	for name, body := range map[string][]byte{
		"4097 bytes": encode("pub", at(maxBodyLength-overhead+1), "", time.Unix(5, 0)),
		"no key":     encode("", at(1), "", time.Unix(5, 0)),
		"no url":     encode("pub", Hit{}, "", time.Unix(5, 0)),
	} {
		if body != nil {
			t.Errorf("%s: got %s, want nothing", name, body)
		}
	}
}

func TestProofTagEscapesAndFallsBack(t *testing.T) {
	if got := string(proofTag("nonsense", `"><script>`, "t", "")); !strings.HasPrefix(got, `<script defer src="https://quietmetrics.dev/qm.js" data-site="&#34;&gt;&lt;script&gt;"`) {
		t.Errorf("got %s", got)
	}
	if got := string(proofTag("https://u:p@stats.example.com:8443/collect", "k", "t", "")); !strings.Contains(got, `src="https://stats.example.com:8443/qm.js"`) {
		t.Errorf("got %s", got)
	}
}

func FuzzMinimizeURL(f *testing.F) {
	for _, seed := range []string{
		"https://user:pass@monsite.fr:8443/a%20b?q=1&ref=x#f", "https://a.fr\\@b.fr/", "http://[::1]:80/?utm_source=a?b&%75tm_medium=c",
		"https://a.fr?x=1#utm_source=a", "https://a.fr/@me?ref=a@b", "://", "https://a.fr/100%?ref=\xff", "a://b://c@d/e",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		minimizeReferrer(raw)
		got := minimizeURL(raw)
		if got == "" {
			return
		}
		if !utf8.ValidString(got) || strings.Contains(got, "#") {
			t.Errorf("minimizeURL(%q) = %q", raw, got)
		}
		_, rest, _ := strings.Cut(got, "://")
		if strings.Contains(rest[:strings.Index(rest, "/")], "@") {
			t.Errorf("minimizeURL(%q) = %q keeps user info", raw, got)
		}
		_, query, _ := strings.Cut(rest, "?")
		for pair := range strings.SplitSeq(query, "&") {
			key, _, _ := strings.Cut(pair, "=")
			if name, err := url.QueryUnescape(key); pair != "" && (err != nil || !slices.Contains(forwardedQueryParams, name)) {
				t.Errorf("minimizeURL(%q) = %q keeps %q", raw, got, key)
			}
		}
		if again := minimizeURL(got); again != got {
			t.Errorf("minimizeURL(%q) = %q, then %q", raw, got, again)
		}
	})
}
