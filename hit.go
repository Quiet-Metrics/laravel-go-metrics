package quietmetrics

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"html"
	"html/template"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Le contrat avec la plateforme, au caractère près : testdata/contract.json
// porte les valeurs calculées par le client PHP.
const (
	optOutMarker   = "qm_ignore"
	optOutLifetime = 157680000
	visitMarker    = "qm_visit"
	visitLifetime  = 600

	siteVerificationPath    = "/.well-known/quietmetrics.json"
	siteVerificationContext = "quietmetrics-site-verification:v1"
	proofContext            = "quietmetrics-proof:v1"

	maxNameLength = 120
	maxBodyLength = 4096
)

// forwardedQueryParams sont les seuls paramètres d'URL qui quittent le site.
var forwardedQueryParams = []string{"utm_source", "utm_medium", "utm_campaign", "ref"}

type payload struct {
	Key       string         `json:"k"`
	Type      string         `json:"t"`
	Name      string         `json:"n,omitzero"`
	URL       string         `json:"u"`
	Referrer  string         `json:"r,omitzero"`
	Language  string         `json:"l,omitzero"`
	Props     map[string]any `json:"p,omitempty"`
	Ongoing   int            `json:"c,omitzero"`
	IP        string         `json:"ip,omitzero"`
	UserAgent string         `json:"ua,omitzero"`
	Timestamp int64          `json:"ts"`
	Proof     string         `json:"pr,omitzero"`
}

// encode rend le corps du hit, ou nil quand il n'y a rien à envoyer.
func encode(publicKey string, hit Hit, proof string, now time.Time) []byte {
	page := minimizeURL(hit.Visit.URL)
	if publicKey == "" || page == "" {
		return nil
	}

	p := payload{
		Key:       clean(publicKey),
		Type:      "pageview",
		URL:       page,
		Referrer:  minimizeReferrer(hit.Visit.Referrer),
		Language:  firstChars(clean(hit.Visit.Language), 5),
		IP:        clean(hit.Visit.IP),
		UserAgent: clean(hit.Visit.UserAgent),
		Timestamp: now.Unix(),
		Proof:     proof,
	}
	if hit.Event != "" {
		p.Type, p.Name, p.Props = "event", firstChars(clean(hit.Event), maxNameLength), scalars(hit.Props)
	}
	if hit.Visit.Ongoing {
		p.Ongoing = 1
	}

	body, err := json.Marshal(p)
	if err != nil || len(body) > maxBodyLength {
		return nil
	}

	return body
}

// scalars garde les seules valeurs que la plateforme lit, ramenées à leur type
// de base : l'encodage d'un type nommé peut échouer ou rendre un objet.
func scalars(props Props) map[string]any {
	kept := make(map[string]any, len(props))
	for name, prop := range props {
		value := reflect.ValueOf(prop)
		switch {
		case value.Kind() == reflect.String:
			kept[clean(name)] = clean(value.String())
		case value.Kind() == reflect.Bool:
			kept[clean(name)] = value.Bool()
		case value.CanInt():
			kept[clean(name)] = value.Int()
		case value.CanUint():
			kept[clean(name)] = value.Uint()
		case value.CanFloat() && !math.IsNaN(value.Float()) && !math.IsInf(value.Float(), 0):
			kept[clean(name)] = value.Float()
		}
	}

	return kept
}

// clean retire l'UTF-8 invalide, que la plateforme refuse.
func clean(text string) string { return strings.ToValidUTF8(text, "") }

// firstChars coupe text à n caractères, et non à n octets.
func firstChars(text string, n int) string {
	for i := range text {
		if n == 0 {
			return text[:i]
		}
		n--
	}

	return text
}

func (m *Metrics) post(ctx context.Context, body []byte) {
	select {
	case m.slots <- struct{}{}:
		defer func() { <-m.slots }()
	default:
		return
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.cfg.Endpoint, bytes.NewReader(body))
	if err != nil {
		slog.DebugContext(ctx, "Quiet Metrics: the endpoint isn't a valid URL.")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	// Vide, Go n'envoie pas l'en-tête : la plateforme prendrait le sien pour
	// celui du visiteur, et écarterait comme robot l'événement d'un job.
	req.Header.Set("User-Agent", "")
	if m.sign != nil {
		timestamp := strconv.FormatInt(time.Now().Unix(), 10)
		req.Header.Set("X-QM-Timestamp", timestamp)
		req.Header.Set("X-QM-Signature", m.sign(timestamp+"."+string(body)))
	}

	res, err := m.client.Do(req)
	if err != nil {
		slog.DebugContext(ctx, "Quiet Metrics: a hit wasn't delivered.", "error", err)
		return
	}
	defer res.Body.Close()
	// Lire la fin d'une réponse courte rend la connexion réutilisable.
	_, _ = io.CopyN(io.Discard, res.Body, maxBodyLength)
	if res.StatusCode >= 300 {
		slog.DebugContext(ctx, "Quiet Metrics: a hit was refused.", "status", res.StatusCode)
	}
}

// signer rend le HMAC-SHA256 par secret, en hexadécimal, ou nil sans clé.
func signer(secret string) func(message string) string {
	if secret == "" {
		return nil
	}

	return func(message string) string {
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = io.WriteString(mac, message)

		return hex.EncodeToString(mac.Sum(nil))
	}
}

// siteVerificationDocument rend la preuve de propriété du site.
func siteVerificationDocument(sign func(message string) string) string {
	return `{"site_verification":["` + sign(siteVerificationContext) + `"]}`
}

func newProofToken(sign func(message string) string) string {
	nonce := make([]byte, 8)
	_, _ = rand.Read(nonce)

	return proofToken(strconv.FormatInt(time.Now().Unix(), 10), hex.EncodeToString(nonce), sign)
}

func proofToken(timestamp, nonce string, sign func(message string) string) string {
	return timestamp + "." + nonce + "." + sign(proofContext + "|" + timestamp + "|" + nonce)[:32]
}

// proofTag charge le traceur en mode « confirm », qui n'envoie ni page vue, ni
// événement, ni cookie. Comme les balises de Laravel, elle porte le nonce de la
// politique de sécurité quand la requête en a un.
func proofTag(endpoint, publicKey, token, nonce string) template.HTML {
	origin, _ := splitOrigin(endpoint)
	origin = cmp.Or(origin, "https://quietmetrics.dev")

	if nonce != "" {
		nonce = ` nonce="` + html.EscapeString(nonce) + `"`
	}

	return template.HTML(`<script defer src="` + html.EscapeString(origin+"/qm.js") +
		`" data-site="` + html.EscapeString(publicKey) +
		`" data-mode="confirm" data-proof="` + html.EscapeString(token) + `"` + nonce + `></script>`)
}

// minimizeURL réduit une URL à son origine, son chemin et ses paramètres de
// campagne, recopiés tels quels. Elle rend "" quand l'URL n'a pas d'hôte.
func minimizeURL(raw string) string {
	origin, rest := splitOrigin(raw)
	if origin == "" {
		return ""
	}

	rest, _, _ = strings.Cut(rest, "#")
	path, query, _ := strings.Cut(rest, "?")
	var kept []string
	for pair := range strings.SplitSeq(query, "&") {
		key, _, _ := strings.Cut(pair, "=")
		if name, err := url.QueryUnescape(key); err == nil && slices.Contains(forwardedQueryParams, name) {
			kept = append(kept, pair)
		}
	}

	page := origin + cmp.Or(path, "/")
	if len(kept) > 0 {
		page += "?" + strings.Join(kept, "&")
	}

	return page
}

// minimizeReferrer réduit le référent à son origine.
func minimizeReferrer(raw string) string {
	origin, _ := splitOrigin(raw)
	if origin == "" {
		return ""
	}

	return origin + "/"
}

// splitOrigin rend « schéma://hôte[:port] », sans identifiants de connexion,
// et la suite telle quelle : url.Parse refuserait un chemin comme /100%.
func splitOrigin(raw string) (origin, rest string) {
	scheme, rest, _ := strings.Cut(clean(raw), "://")
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority, rest = rest[:end], rest[end:]
	} else {
		rest = ""
	}
	u, err := url.Parse(scheme + "://" + authority)
	if err != nil || u.Scheme == "" || u.Hostname() == "" || !utf8.ValidString(u.Host) {
		return "", ""
	}

	return u.Scheme + "://" + u.Host, rest
}

// isHTMLPageResponse dit si la réponse est un document HTML affiché, pages
// d'erreur comprises, jamais une redirection, une réponse vide ou un fichier.
func isHTMLPageResponse(method string, status int, contentType, disposition string) bool {
	return method == http.MethodGet &&
		(status >= 200 && status < 300 || status >= 400 && status < 600) &&
		status != http.StatusNoContent && status != http.StatusResetContent &&
		slices.Contains([]string{"text/html", "application/xhtml+xml"}, firstToken(contentType)) &&
		firstToken(disposition) != "attachment"
}

func firstToken(header string) string {
	token, _, _ := strings.Cut(header, ";")

	return strings.ToLower(strings.TrimSpace(token))
}

// announcesPrefetch lit la valeur et pas la seule présence de l'en-tête :
// Sec-Purpose peut porter d'autres jetons.
func announcesPrefetch(headers ...string) bool {
	return slices.ContainsFunc(headers, func(header string) bool {
		header = strings.ToLower(header)

		return strings.Contains(header, "prefetch") || strings.Contains(header, "prerender")
	})
}

// optOutSignal lit ce que l'URL demande. Toute autre valeur que 1 et 0 ne dit
// rien : un lien tronqué ne remet personne dans la mesure.
func optOutSignal(value string) (optOut, asked bool) {
	return value == "1", value == "1" || value == "0"
}
