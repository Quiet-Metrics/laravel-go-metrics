# laravel-go-metrics

![Quiet Metrics : pont Laravel Go](art/banner.png)

> 🇬🇧 [English version](README.md)

Pont Laravel Go de [Quiet Metrics](https://quietmetrics.dev) (QuietSystems) : pages vues serveur automatiques via middleware, événements personnalisés, faux pour vos tests. Le tracking se fait à 100 % côté serveur, sans JS et sans cookie d'identification ni de traçabilité, invisible pour les adblockers.

**Laravel Go est en bêta** : une version 0.x du framework peut casser ce paquet. Cette version a été testée avec `go.laravel.com` v0.7.0, sur Go 1.27.

> **Option avancée.** Pour la plupart des sites, le [script](https://quietmetrics.dev/fr/docs/installation) est le mode recommandé : il ne compte que les navigateurs qui affichent vraiment la page. La mesure côté serveur n'est arrêtée par aucun adblocker, mais elle compte toutes les pages servies, robots compris : sur un site que les robots visitent beaucoup, les chiffres peuvent être très gonflés. Pour les pages vues, choisissez l'un ou l'autre : avec les deux, une même page peut compter deux fois. Le script pour les pages vues, plus des événements envoyés par le serveur, reste un montage valable.

## Installation

```bash
go get github.com/Quiet-Metrics/laravel-go-metrics
```

Déclarez le paquet dans `bootstrap/app.go`, puis choisissez ce qui est suivi :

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
			// ... vos propres middlewares
		},
		// ...
	}
}
```

Installer le paquet ne mesure rien à lui seul : seules les requêtes qui passent par `TrackPageview` sont comptées.

## Configuration

Variables d'environnement :

```dotenv
# Clés du site, panneau « Installation » du tableau de bord Quiet Metrics.
QUIET_METRICS_PUBLIC_KEY=qm_pub_xxxx
# INDISPENSABLE en envoi serveur : active le mode signé (HMAC), seul cas où
# l'IP/UA du visiteur transmis par votre serveur font foi. Sans elle, tous
# les hits porteraient l'IP de votre serveur : un seul visiteur compté.
QUIET_METRICS_SECRET_KEY=qm_sec_xxxx

# Facultatives, avec leur valeur par défaut :
QUIET_METRICS_ENDPOINT=https://quietmetrics.dev/api/v1/collect
QUIET_METRICS_TRACK_404=false            # true ajoute un événement « 404 » à la page vue
QUIET_METRICS_SEO_CRAWL=false            # true autorise l'onglet SEO de Quiet Metrics à explorer le site
QUIET_METRICS_OPT_OUT_MIDDLEWARE=true    # false limite ?qm_ignore aux pages suivies
```

Sans clé publique, rien n'est envoyé : laissez-la vide en développement et en préproduction, ou utilisez les clés d'un autre site.

Chaque réglage se change aussi dans le code, après la lecture de l'environnement :

```go
quietmetrics.New(func(cfg *quietmetrics.Config) {
	cfg.Track404 = true
})
```

**Derrière un proxy ou un CDN**, réglez `m.TrustedProxies` dans `bootstrap/app.go`, comme le demande le framework : l'adresse IP du visiteur, le schéma et l'hôte en découlent. Le paquet n'a pas de réglage à lui.

## Usage

### Middleware : pages vues automatiques

Sur tout le groupe web, comme ci-dessus, ou seulement sur certaines routes :

```go
route.Get("/tarifs", tarifs.Show).Middleware(quietmetrics.TrackPageview{})
```

Les pages vues automatiques sont les documents HTML/XHTML affichés en réponse à un `GET`, pages d'erreur 404/500 comprises. Les redirections, réponses vides (204/205), PDF, JSON et pièces jointes sont exclus, ainsi que l'AJAX, les préchargements annoncés et les visiteurs exclus. Une requête qui passe deux fois par le middleware compte une fois.

- **Inertia** : seuls les chargements complets de page sont comptés. Les navigations suivantes sont des échanges JSON, que le serveur ne distingue pas des autres appels. Pour une application Inertia, le script est le meilleur choix.
- **Adresses inconnues** : les nouvelles applications Laravel Go terminent `routes/web.go` par une route de repli qui exécute le groupe web. Leurs pages 404 sont donc comptées, y compris celles des robots qui cherchent `/wp-login.php`. Pour les écarter, écrivez `route.Without(quietmetrics.TrackPageview{}).Fallback(...)`.
- **Caches de page entière** : une page servie par un cache placé devant l'application ne l'atteint jamais, et n'est pas comptée.
- **Fichiers et gestionnaires enveloppés** : un fichier HTML envoyé avec `web.File`, ou une page écrite par un `http.Handler` enveloppé, n'est pas compté : son type n'est connu qu'après le passage du paquet.

`QUIET_METRICS_TRACK_404=true` émet en plus un événement `404` avec le chemin de la page. Chacun consomme le quota. Activez-le ici ou via `data-404` dans le script, pas les deux.

### Événements personnalisés

```go
// Dans un gestionnaire, ou tout code qui reçoit le contexte de la requête.
quietmetrics.Event(r, "inscription", quietmetrics.Props{"plan": "pro"})

// Dans un job ou une commande, il n'y a pas de page courante : sans URL, rien ne part.
quietmetrics.Event(ctx, "renouvellement", quietmetrics.Props{"plan": "pro"}, func(v *quietmetrics.Visit) {
	v.URL = "https://monsite.fr/facturation"
})
```

Les propriétés sont des chaînes, des booléens et des nombres (30 clés max) ; le reste est écarté. Dans une requête, l'événement respecte le refus du visiteur. Dans une transaction de base de données, il attend la validation, et une annulation l'abandonne.

### Dans vos tests

```go
import "github.com/Quiet-Metrics/laravel-go-metrics/quietmetricstest"

func TestSigningUpIsMeasured(t *testing.T) {
	client := tests.New(t)
	metrics := quietmetricstest.New(t, client)

	client.Post("/register", form).AssertRedirect("/dashboard")

	metrics.AssertEventSent("inscription", quietmetrics.Props{"plan": "pro"})
	metrics.AssertPageviewSent()
}
```

Autres assertions : `AssertEventNotSent("nom")` et `AssertNothingSent()` ; `Hits()` rend tout ce qui a été enregistré. Le faux n'a pas besoin de clés, n'envoie rien, et enregistre ce que votre application demande, avant la minimisation faite à l'envoi.

## S'exclure de la mesure

Un visiteur peut demander à ne plus être compté, sans compte et sans écrire à personne :

```
https://monsite.fr/?qm_ignore=1     ne plus être compté
https://monsite.fr/?qm_ignore=0     être compté à nouveau
```

Le marqueur est un **cookie propriétaire de votre site**, nommé `qm_ignore` et valant `1` (`path=/`, `samesite=lax`, `secure` en https, cinq ans). Il se pose depuis **n'importe quelle URL** à laquelle l'application répond, et pas seulement depuis les pages suivies. Rien à câbler. Il ne contient aucun identifiant (sa valeur est la même chez tout le monde), il n'est jamais transmis à Quiet Metrics, et il n'existe que pour arrêter la mesure. Le traceur JavaScript lit le même cookie : une seule visite suffit pour les deux modes de suivi.

## Continuité de visite

Quand l'empreinte visiteur change en cours de visite (4G puis wifi), la même personne compterait sinon pour deux visiteurs uniques le même jour. Un second **cookie propriétaire de votre site** ferme cet écart : `qm_visit`, valant `1` (`path=/`, `samesite=lax`, `secure` en https), sur une fenêtre glissante de dix minutes repoussée à chaque page mesurée.

Sa valeur est la même chez tout le monde : elle n'identifie personne. Il n'est jamais écrit chez quelqu'un qui a refusé la mesure, ni quand rien n'est mesuré. Les deux cookies échappent au chiffrement des cookies de Laravel, puisque le traceur JavaScript doit les lire ; vos propres réglages d'`EncryptCookies` ne sont pas touchés.

À savoir si votre site est mis en cache : une réponse mesurée porte un en-tête `Set-Cookie`, que certains reverse proxys et CDN prennent comme une raison de ne pas la stocker.

## Preuve de rendu (facultatif)

La mesure côté serveur compte toutes les pages envoyées, robots compris. Pour voir combien de ces pages un vrai navigateur a chargées, appelez la fonction dans le `<head>` de votre gabarit ou de votre vue racine Inertia (`resources/views/app.html`), sur les pages suivies :

```html
{{quietMetricsProof}}
```

Elle écrit une balise `<script>` avec un jeton à usage unique ; la page vue serveur porte le même jeton, et le navigateur le renvoie quand il charge la page. Le tableau de bord montre alors les pages vues **confirmées par le navigateur**. La clé secrète est nécessaire ; sans elle, ou pour un visiteur exclu, rien n'est écrit. Aucun cookie, rien n'est stocké dans le navigateur. Avec un autre moteur de gabarits, `quietmetrics.ProofTag(ctx)` rend la même balise.

C'est un plancher, pas un nombre de personnes : un visiteur dont le navigateur bloque le message n'est pas confirmé, un robot qui exécute JavaScript l'est. Les chiffres habituels ne changent pas. Si le site a une Content-Security-Policy, la balise porte le nonce donné à `vite.WithCSPNonce` ; sans nonce, autorisez le service dans `script-src`. Si la politique limite `connect-src`, autorisez-le là aussi.

## Crawl SEO

L'onglet SEO de Quiet Metrics n'explore qu'un site qui prouve appartenir au compte qui l'a déclaré. Avec une clé secrète et `QUIET_METRICS_SEO_CRAWL=true`, le paquet sert cette preuve sur `/.well-known/quietmetrics.json`, à `GET` et `HEAD` seulement, avec `Cache-Control: no-store`. Le document contient un HMAC-SHA256 calculé avec votre clé secrète, jamais la clé elle-même.

Éteint par défaut : le chemin appartient alors à votre application.

## Comment ça marche

Le paquet installe un seul middleware global, le plus à l'extérieur, qui lit les cookies tels que le navigateur les a envoyés et voit la réponse finale. Le hit part dans le travail d'arrière-plan du framework, après la réponse : la page n'attend jamais, et un arrêt propre laisse finir les envois en cours. Un envoi dure deux secondes au plus, ne suit aucune redirection, et au-delà de 64 en même temps, les hits sont abandonnés plutôt qu'empilés. Tout échec est silencieux, à part une ligne de journal `debug` qui ne contient jamais les clés.

Seul ce que la plateforme lit est transmis : l'adresse de la page réduite à son origine, à son chemin et aux paramètres `utm_source`, `utm_medium`, `utm_campaign` et `ref` ; le référent réduit à son origine ; l'adresse IP, le User-Agent et la langue du visiteur.

## Tests

```bash
go test -race ./...
```

La suite fait tourner une vraie application Laravel Go face à un point de collecte local, et rejoue les valeurs calculées par le [client PHP](https://github.com/Quiet-Metrics/php-metrics) (`testdata/contract.json`).

## Sécurité

Une faille à signaler ? En privé, comme l'explique [SECURITY.md](SECURITY.md).

## Licence

MIT. Un produit [QuietSystems](https://quietsystems.dev) pour [Quiet Metrics](https://quietmetrics.dev).
