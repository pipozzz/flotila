# Nové admin UI pre flotilu

**Stav (2026-12-11):** implementované, zapojené a v `main`. Overené na skutočnom serveri
(`flotila` + dev Nomad na porte 34646) aj na mock dátach; obnovu zo zálohy len na
mock dátach (dev server nemá restic úložisko).

- `web/` – Svelte 5 + Vite + Tailwind v4, Geist (self-hosted, len latin + latin-ext).
- Obrazovky: prihlásenie, prehľad flotily, mapa prostredia (edge → appky → databázy
  s animovanými prepojeniami, hover zvýrazní väzby; zoznamový režim), detail appky
  (živé metriky, služby a inštancie, logy so streamom/filtrom, buildy s logom a
  rollbackom, konfigurácia), detail databázy (metriky, logy, prístupové údaje na
  požiadanie, zálohy, napojené appky), ⌘K paleta, tmavý/svetlý/systémový režim.
- UI je v angličtine.
- Formuláre: nová/úprava appky (zdroj image/git s builderom auto/Dockerfile/Railpack, služby s doménami, veľkosťou,
  príkazom a volumes, napojenie DB, premenné vrátane vloženia `.env`, záloha) a
  databázy; mazanie s potvrdením názvom a voľbou zmazania dát.
- Shell: záložka Shell v detaile appky (deployer) a databázy (admin), xterm.js
  cez `/api/{apps|dbs}/{id}/exec`; xterm sa načíta až pri otvorení (vlastný chunk).
- Používatelia (`#/users`, admin): pridanie, rola, obmedzenie na projekty, roly
  v jednotlivých projektoch (bindings), heslo, tokeny (aj obmedzené na projekty
  a rolu), zmazanie; sekcia Teams (členovia a ich roly v projektoch). Tlačidlá
  v detaile appky/DB a prostredia sa riadia rolou v danom projekte
  (`can.deploy(id)`, `me.project_roles`). Účet (`#/account`): zmena hesla a vlastné API tokeny
  (s príkazom `flotila login <url>` na skopírovanie pre CLI).
- Zálohy: záložka Backups v detaile databázy aj appky (ak má zálohu): plán,
  snapshoty (pri DB aj z iných databáz rovnakého typu), obnova s potvrdením
  názvom (admin) a živý log poslednej obnovy. **Back up now** na karte Backups
  v prehľade DB (deployer).
- Obnova k času (postgres s `backup.pitr`, prepínač vo formulári DB): sekcia
  „Point-in-time recovery“ v záložke Backups (okno od–do, chvíľa v časovom
  pásme prehliadača alebo „najneskôr“, názov novej DB; admin). Nová DB ukazuje
  pruh „Restoring / Restored / Restore failed from …“ s logom obnovy. Karta
  „Point apps here“ v prehľade DB (deployer): presunie appky prostredia z inej
  DB rovnakého typu (linky, odkazy, env groups prostredia) a ukáže výsledok.
- Skúšky obnovy (`backup.drill`, prepínač „Restore drill“ vo formulári DB s
  plánom a voliteľnou kontrolou): karta „Restore drills“ v záložke Backups
  (plán, kontrola, posledné behy so stavom, snapshotom, výsledkom kontroly
  alebo chybou; „Run drill now“ pre deployera, kým beží, obnovuje sa každých
  5 s). Prehľad DB ukazuje plán skúšky v karte Backups.
- Dumpy (postgres, mysql, mariadb, mongodb, redis, libsql): karta „Dumps“
  v záložke Backups pod skúškami obnovy. „Dump now“ (živá DB) a „From latest
  backup“ (ak má zálohy) pre deployera; zoznam posledných 10 so stavom,
  zdrojom, autorom a veľkosťou, kým beží, obnovuje sa každé 4 s; „Download“
  vypýta 15-minútový odkaz a stiahne súbor, X ho zmaže.
- Rotácia hesla (`rotate`, postgres/mysql/mariadb/redis bez replík): vo
  formulári DB prepínač „Password rotation“ s výberom On demand only /
  every 7/30/90/180 days (pri zapnutí/vypnutí varovanie o jednom reštarte).
  Na Overview DB karta „Password rotation“: plán, posledná a ďalšia rotácia,
  grace perióda (mysql, redis), chyba, posledných 5 behov, „Rotate now“
  (deployer) s potvrdením koľko appiek sa reštartuje. Po rotácii sa skryjú
  načítané credentials.
- Cron: sekcia „Cron jobs“ vo formulári appky (názov, plán, časová zóna, príkaz,
  zdroje, zapnuté/pozastavené) a záložka Cron v detaile appky (ak má záznamy):
  ďalší beh, posledné behy so stavom, log behu, **Run now** (deployer).
- Release: pole „Release command“ v sekcii Source formulára appky a záložka
  Release v detaile (ak ho appka má): stav posledného behu pre nový image,
  pokus, výstup, **Retry** po zlyhaní (deployer). Rollouty ukazujú stav
  Releasing.
- Konfigurácia v repozitári: vo formulári git appky pole „Config file in
  the repository“ (`source.config_path`); v Config tabe riadok Config file
  s tým, čo posledný build nastavil, chybou alebo deklarovanými env bez
  hodnoty; build s neplatným súborom je v zozname failed s dôvodom.
- Builds (záložka git appky): build z `flotila deploy -dir` má namiesto
  vetvy čip „local upload“ (sha v title); pod zoznamom nápoveda k
  `flotila deploy -dir .`.
- Runs (záložka appky): jednorazové príkazy v obraze appky s jej env
  a databázami. Formulár (príkaz, Interactive, Stop after) pre deployera,
  zoznam behov za poslednú hodinu (stav, exit kód, kto, kedy, Stop/Remove),
  výstup vybraného behu (sleduje sa, kým beží); interaktívny beh otvorí
  terminál (Shell s `run`), ktorý beh po zatvorení odstráni.
- Env groups (nastavenia projektu): zdieľané premenné projektu alebo jedného
  prostredia, hodnoty len na zápis (Keep/Replace/Clear), appky, ktoré skupinu
  berú; zmazanie len nepoužitej. Vo formulári appky výber skupín (poradie
  = priorita) a nápoveda k odkazom `${{api.URL}}`; detail appky ich ukazuje.
  Rollouty spustené platformou ukazujú dôvod („env group mail changed“).
  Plán zo súboru (#/plan) ukazuje zmeny skupín ako „env group“
  (`meno (all environments)` alebo `prostredie / meno`, odkaz na projekt).
- Secret stores (nastavenia projektu pod env groups): Vault, 1Password Connect,
  Infisical; zoznam s adresou, typom prihlásenia, intervalom kontroly a appkami
  či skupinami, ktoré store používajú. Pridanie a úprava len admin (prihlasovacie
  údaje len na zápis, prázdne = ponechať), Test (deployer) overí prihlásenie a
  voliteľne `path#key` bez ukázania hodnoty. Nápoveda v env editore appky
  ukazuje `${{secret:vault:myapp/db#password}}`.
- Edge (`#/edge`, admin, v navigácii pod Cluster): dlaždice (zdravé edge
  uzly, image a verzia jobu, počet domén a TCP portov, súhrn certifikátov),
  tabuľka uzlov (adresa a verejná IP, stav alebo dôvod, Caddy alokácia,
  uptime, reštarty, posledná udalosť), certifikáty každej domény (stav,
  vydavateľ, expirácia, posledná chyba ACME z logu edge; **Check again**),
  routy s filtrom (doména → appka a služba, presmerovanie alebo status
  stránka; maintenance, IP pravidlá, basic auth, chybové stránky, wildcard,
  konflikt; inštancie) a TCP porty, nastavenia (CA, DNS provider, wildcardy,
  mená credentials; upraviteľné ACME email, trusted proxies, client IP
  hlavičky), pod tým Edge DNS, unknown app page a CrowdSec (presunuté zo
  System, kde ostal odkaz).
- Registre (System, admin): prihlasovacie údaje k súkromným registrom podľa hostu
  (heslo len na zápis, počet appiek na hoste), pridanie, úprava, odobratie.
- Edge DNS (Edge, admin): A záznamy zdravých edge uzlov u providera
  (Cloudflare, Route 53, Hetzner, DigitalOcean: výber vo formulári, pri
  Route 53 aj Access key ID, token sa pri zmene providera musí zadať); stav
  uzlov, **Sync now**, úprava a odobratie (záznamy ostávajú).
- Unknown app page (Edge, admin): HTML stránka edge pre domény bez appky,
  náhľad zdroja a úprava v modáli (prázdne = predvolené „unknown app“).
- Údržba a chybové stránky: sekcia „Maintenance & error pages“ pri webovej
  službe vo formulári appky (prepínač, správa, IP, ktoré prejdú, správy pre
  502/503/504); v detaile appky čip „maintenance“ a tlačidlo
  **Maintenance** / **End maintenance** pri službe s doménou (deployer).
- Uptime (`#/uptime`, v navigácii pod Watches): tabuľka kontrol (stav, cieľ,
  interval, uptime 24 h a 30 dní, priemerná odozva, posledný beh, chyba pri
  výpadku) a zoznam status stránok s verejnou adresou; **New check** (modál:
  projekt, názov, HTTP/TCP, URL alebo host:port, interval, timeout,
  očakávaný status, text v odpovedi, pozastavenie) a **New status page**.
  Detail kontroly (`#/uptime/checks/<id>`): stav s pruhom pri výpadku,
  dlaždice uptime 24 h/7/30/90 dní a odozvy, pruhy denného uptime za 90 dní,
  graf odozvy posledných behov, posledné behy; **Run now**, Pause/Resume,
  Edit, Delete (deployer). Status stránka (`#/uptime/pages/<name>`): verejný
  odkaz, incidenty s aktualizáciami (formulár stav + správa pri každom),
  **Report incident** (názov, dopad, dotknuté komponenty, stav, správa),
  nastavenia (titulok, vlastná doména, popis, komponenty z kontrol
  projektu s verejným názvom a poradím, prepínač **Email subscriptions**
  s emailovým kanálom). **Schedule maintenance** (modál: názov, od–do,
  dotknuté komponenty, správa); sekcia Maintenance so stavom okna
  (scheduled/in progress/ended) a Cancel/End now. Sekcia Subscribers
  (deployer): emaily a webhooky, „pending“ pri nepotvrdených, pridanie
  emailu alebo URL webhooku, secret webhooku raz v modáli. Alert „Check
  down“ v Notifications.
- AI agenti (Account pod API tokenmi): adresa MCP endpointu, príkaz
  `claude mcp add` a JSON konfigurácia na skopírovanie, zoznam toolov pre
  rolu používateľa (zapisujúce oranžovo, popis v title).
- Events (`#/events`, v navigácii pod Uptime, každá rola): log udalostí od
  najnovšej (ikona a farba podľa typu, pri zmenách cez API používateľ,
  metóda, cesta a kód odpovede, odkaz na appku či databázu, projekt, čas a
  číslo udalosti), filter projektu a typu (skupiny: zmeny, deploye a buildy,
  rollouty, joby, alerty) v URL, nové udalosti pribúdajú samé (každých 10 s,
  zvýraznené), **Older events** stránkuje späť.
- Components (`#/components`, admin, v navigácii pod Edge): dlaždice
  (nainštalované, vyžadujú pozornosť, chýbajúce), karta každého jobu
  flotily so stavom (Healthy/Degraded/Down/Scheduled/Not installed), job,
  image, inštancie a uzly alebo rozvrh a posledný beh, „Needed for“,
  odkaz na dokumentáciu; chýbajúci ukáže príkaz `nomad job run` na
  skopírovanie a **Install**, nainštalovaný **Settings** a **Remove** s
  potvrdením názvom jobu; CrowdSec odkazuje na Edge. Install/Settings:
  modál s premennými job súboru (predvolené hodnoty, popis, upozornenia
  čo UI nevie, napr. tokeny), **Preview changes** (Nomad plan: nový job
  alebo zoznam zmien, skupiny čo sa nedajú umiestniť), potom
  **Install**/**Apply**; zmena hodnoty zahodí náhľad. Karta Build
  registry má navyše **Storage and login**: doména, kde sú obrazy (disk
  uzla alebo S3 bucket: endpoint, bucket, región, kľúče len na zápis s
  „stored“ v placeholderi), **Test bucket**, upozornenie keď builduje
  FLOTILA_REGISTRY; po uložení nenainštalovanej registry sa otvorí Install.
  Komponent za vydaním má odznak **Update available**, riadok „This
  release“ (obraz bežiaci → z vydania), tlačidlo **Update** (ten istý
  modál, hodnoty s obrazmi vydania, rámik „This release updates“) a
  dlaždica Need attention ukazuje počet aktualizácií.
  Log search a grafy histórie pri 503 (chýbajúci komponent) ukážu adminovi
  odkaz „Install … on the Components page →“, ostatným vetu, že to môže
  nainštalovať admin.
- Security (`#/security`, v navigácii pod Events, každá rola): dlaždice
  (počet appiek podľa najhoršej závažnosti, neskenované), tabuľka appiek
  s obrazom, počtami Critical/High/Medium/Low a časom skenu (najhoršie
  hore, filter textu a „Critical or high / Not scanned / Scan failed“),
  odkaz na záložku appky; pod tým **Scanning settings** (admin mení,
  ostatní vidia): zapnutie, blokovanie deployu od závažnosti, rescan
  v hodinách, Trivy image, len opraviteľné; bežiaci sken.
- Záložka Security appky (keď má image): obraz, čas skenu, **Scan now**
  (deployer), dlaždice podľa závažnosti, chyba skenu, upozornenie keď
  politika blokuje tento obraz, tabuľka zraniteľností (závažnosť, CVE
  s odkazom, popis, balík a target, inštalovaná a opravená verzia) s
  filtrom závažnosti a textu. Pod tým rozbaľovacia karta Packages (počet
  balíkov, filter, tabuľka balík/verzia/licencia/kde, max 500 riadkov) a
  tlačidlo **CycloneDX** na stiahnutie SBOM.
- Security stránka: karta **Find a package** (meno alebo meno@verzia),
  výsledky ako appky s čipmi nájdených balíkov. Builds: pri live builde
  odkaz SBOM.
- Quota and usage (nastavenia projektu, nad webhookmi): päť dlaždíc (CPU,
  pamäť, appky, databázy, zväzky) s rezervovaným „X of limit“ a pruhom
  (oranžový od 90 %, červený nad limitom), „running now“ pri CPU a pamäti
  z metrík, tabuľka po prostrediach; admin **Set/Edit quota** (modál,
  prázdne = bez limitu).
- Right-sizing (nastavenia projektu, pod Quota and usage; aj na tabe
  Metrics appky pod History): prepínač okna 7d/14d, veta o úspore
  („X MHz less CPU and Y less memory reserved“), tabuľka služieb (v
  projekte s odkazom na appku): CPU a pamäť ako prečiarknutá rezervácia →
  návrh (červený pri malej, oranžový pri veľkej), pod tým busy/peak, čip
  Too small / Too big / Fits / Not enough data s dôvodom, **Apply** pre
  deployerov (modál, potom PATCH služby). V projekte len služby s
  návrhom, „Show N more“ ukáže zvyšok. Bez Promethea vysvetlenie namiesto
  tabuľky.
- Webhooky (nastavenia projektu pod env groups, admin): zoznam so stavom
  (doručuje, zlyháva s časom ďalšieho pokusu, pozastavený), URL a typmi
  udalostí; **Deliveries** rozbalí posledných 30 doručení (udalosť, pokus,
  výsledok, trvanie), **Send test**, Pause/Resume, Edit (URL, typy alebo
  všetky, pozastavenie, nový podpisový kľúč), Delete. Po vytvorení alebo
  rotácii modál s kľúčom na skopírovanie (zobrazí sa iba raz).
- CrowdSec (Edge, admin): zapnutie, komunita a enrollment kľúč, stav (LAPI,
  agenti), scenáre za 24 h, zablokované adresy s **Unblock** a ručné
  blokovanie adresy či rozsahu.
- Notifikácie (`#/notifications`, admin): kanály slack/discord/telegram/webhook,
  udalosti, projekty, testovacia správa.
- Nastavenia projektu (`#/p/<p>/settings`, admin): popis, prostredia (kópia
  prostredia, zrušenie), PR náhľady (`previews`), zmazanie prázdneho projektu.
  Nový projekt z prehľadu. Škálovanie služby (−/+) cez `PATCH /api/apps/{id}`.
- Prihlásenie heslom alebo API tokenom / `FLOTILA_TOKEN` (token len pre túto kartu,
  `sessionStorage`; posiela sa ako `Bearer` aj ako websocket subprotokol `bearer.<token>`).
- Štítky appiek (`labels`): pole vo formulári appky (`key=value`), čipy v mape,
  zozname a detaile appky.
- Rollouty (`#/rollouts`): zoznam, detail po dávkach so živou obnovou a
  Pause/Resume/Abort, nový rollout (štítky + projekt/prostredie, image, premenné,
  JSON merge patch, kanárik, veľkosť dávky, pauza, záloha, náhľad cez `dry_run`
  pred spustením). Notifikácie ponúkajú aj `rollout_*` udalosti zo servera.
  Overené na skutočnom serveri: náhľad s chybami jednotlivých appiek
  (spustenie zablokované), rollout 4 appiek po dávkach, pauza a pokračovanie.
  API čísluje dávky od 0, UI ich ukazuje od 1.
- Nové UI pokrýva všetko, čo staré UI.
- Go: `internal/server/fs.go` – `uiHandler()` servíruje `ui/dist` na `/` a staré
  UI na `/legacy/`; bez buildu (čistý `go build`) ostáva staré UI na `/`.
  `/assets/*` immutable cache, `index.html` no-cache. Test: `fs_test.go`.
- Dockerfile: Node stage → `ui/dist` → Go stage; image distroless, 19 MB.
- `npm run dev` (proxy na `FLOTILA_URL`), `npm run build`, `npm run demo`
  (jeden HTML súbor s mock dátami v `web/dist-demo/`), `?mock` v dev.
- Veľkosť: JS 47 kB gzip, CSS 9 kB gzip, fonty ~84 kB (woff2, cache navždy).

Pôvodný návrh nasleduje.

---

## Návrh

## Odporúčanie

**Svelte 5 + Vite + Tailwind v4, čisté SPA (bez SvelteKitu), build do
`internal/server/ui/dist`, embedované cez `go:embed`.**

Prečo:

- Najbližšie k tomu, čo robí Stalwart (Leptos = reaktívne komponenty kompilované
  bez virtuálneho DOM-u). Svelte je to isté pre JS: komponenty sa skompilujú,
  runtime je malý, žiadny WASM.
- Komponenty v štýle Preline/Tailwind UI sa dajú prepísať 1:1 (Preline je len
  HTML + Tailwind triedy; jeho JS pluginy netreba, Svelte rieši stav sám).
- SvelteKit netreba: flotila má jeden `index.html`, hash routing (`#/p/shop/staging`)
  a Go server nemusí riešiť SPA fallback. SvelteKit + adapter-static by pridal
  konvencie a build zložitosť bez prínosu.

## Porovnanie

| | **Svelte 5 + Tailwind** (odporúčam) | Preact + Tailwind | Vanilla + Tailwind CLI |
|---|---|---|---|
| Jedna binárka, bez CDN | áno (`dist/` → `go:embed`) | áno | áno |
| Build v Dockerfile/CI | Node stage, `npm ci && vite build` (~5 s) | rovnako | len Tailwind standalone binárka, bez Node |
| Veľkosť (gzip) | prototyp: 21.5 kB JS + 5.5 kB CSS (meraný) | odhad podobný, runtime ~4 kB, kód JSX väčší | CSS ~5 kB, JS ako dnes (~22 kB celé UI) |
| Údržba | komponenty, reaktivita bez boilerplate, `svelte-check` pre typy | React ekosystém, ale hooky/JSX viac kódu na formuláre | ťažko rastie: dnešných 1000 riadkov string templating, ručné escapovanie, žiadne komponenty |
| Dark mode | `dark:` varianty, `.dark` na `<html>`, prepínač system/light/dark | rovnako | rovnako (to je vlastnosť Tailwindu) |
| Prístupnosť | dobré: kompilátor hlási a11y varovania (chýbajúci label, alt, role…) | žiadne vstavané kontroly | žiadne kontroly |
| Učenie pre Go vývojára | nízke, HTML + trochu `$state` | stredné (React mentálny model) | žiadne |

Vanilla + Tailwind CLI je rozumná *medzi-krok* (pekný vzhľad, žiadny Node), ale
neodstráni hlavný problém – ručne skladané HTML stringy pri formulároch
(appka s viacerými službami, volumes, env, DB linky). Preact je OK, ale v ničom
nie je lepší ako Svelte a a11y lint v kompilátore Svelte je pri cieli
„vymakané UI“ veľké plus.

## Štruktúra

```
web/                         # zdroj frontendu (nový)
  package.json, package-lock.json
  vite.config.js             # outDir: ../internal/server/ui/dist
  index.html                 # téma sa nastaví pred prvým vykreslením
  src/
    main.js, app.css         # Tailwind v4 + @theme tokeny (accent farba na 1 mieste)
    App.svelte               # shell: sidebar, topbar, hash router
    lib/api.js               # fetch wrapper, 401 → login
    lib/mock.js              # fixtures v tvare skutočných odpovedí (?mock)
    components/              # StatusBadge, Replicas, EnvTabs, ThemeToggle, …
    routes/Projects.svelte   # prototypovaná obrazovka
internal/server/ui/
  index.html, vendor/        # dnešné UI (počas migrácie /legacy/)
  dist/                      # build výstup, v .gitignore
```

xterm.js: ostáva ako npm závislosť (`@xterm/xterm`, `@xterm/addon-fit`) a načíta
sa lazy (`import()`) len pri otvorení shellu, takže nezväčší hlavný bundle.

## Zmeny v Go

```go
//go:embed ui
var uiFS embed.FS

func subFS() fs.FS {
	// Nové UI, ak je zbuildované; inak dnešné (go build bez Node stále funguje).
	if f, err := fs.Sub(uiFS, "ui/dist"); err == nil {
		if _, err := fs.Stat(f, "index.html"); err == nil {
			return f
		}
	}
	f, _ := fs.Sub(uiFS, "ui")
	return f
}
```

- Počas migrácie: nové UI na `/`, staré na `/legacy/` (alebo naopak s
  prepínačom), kým nová obsahuje všetky obrazovky.
- `/assets/*` majú hash v názve → `Cache-Control: public, max-age=31536000, immutable`;
  `index.html` → `no-cache`.
- `dist/` v `.gitignore` znamená, že `go install` bez Node dá staré UI. Ak má
  `go install github.com/pipozzz/flotila/cmd/flotila` dávať nové UI, treba
  `dist/` commitovať (CI overí, že je aktuálny). Flotila sa nasadzuje ako
  image, takže odporúčam necommitovať.

## Zmeny v Dockerfile

```dockerfile
FROM node:24-alpine AS ui
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build            # → /src/internal/server/ui/dist

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/internal/server/ui/dist ./internal/server/ui/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /flotila ./cmd/flotila

FROM gcr.io/distroless/static:nonroot
COPY --from=build /flotila /flotila
EXPOSE 8080
ENTRYPOINT ["/flotila"]
```

Do `.dockerignore` pridať `web/node_modules`. Výsledný image ostáva distroless,
Node je len v build stage. CI: rovnaký `npm ci && npm run build` pred
`go test`, plus `npx svelte-check`.

## Prototyp

- Spustenie: `cd web && npm install && npm run dev`, otvoriť `http://localhost:5173/?mock`.
- Proti skutočnej flotile: `FLOTILA_URL=http://127.0.0.1:18080 npm run dev`
  (Vite proxy na `/api`; session cookie sa nastaví pre `localhost:5173`, takže
  stačí login obrazovka v novom UI – v prototype zatiaľ nie je, 401 len vypíše hlášku).
- Čo ukazuje: sidebar s projektmi, záložky prostredí (ARIA tabs, šípky),
  karty appiek s doménami a tabuľkou služieb (bežiace/želané inštancie),
  tabuľka databáz, skeleton pri načítaní, prázdne stavy, prepínač témy
  system/light/dark, skip-link, responzívny off-canvas sidebar.
- Dáta: `GET /api/projects`, `/api/apps`, `/api/dbs`; filtrovanie podľa
  projektu/prostredia na klientovi.

## Postrehy k API (pre neskôr, nie súčasť tohto návrhu)

- `GET /api/apps` a `/api/dbs` vracajú všetko; pri veľa appkách by pomohlo
  `?project=&environment=`.
- Súhrn appky (`appSummary`) neobsahuje napojené databázy – karta appky ich
  preto nevie ukázať bez `GET /api/apps/{id}` pre každú appku.
- `listApps` volá Nomad 2× na appku; pri live obnovovaní zoznamu (polling)
  to stojí za zváženie (napr. jeden `Jobs().List` s prefixom).

## Postup migrácie (návrh)

1. Zaviesť `web/`, Dockerfile stage a fallback v `subFS` (nové UI na `/next/`).
2. Login + projekty (táto obrazovka) + detail appky (status, logy, metriky).
3. Formuláre appky/DB (služby, volumes, env, linky), buildy, zálohy.
4. Shell (xterm lazy), používatelia, tokeny, notifikácie.
5. Prepnúť `/` na nové UI, staré zmazať.

- 2026-12-09: parita so starým UI overená (checklist v zdieľaných poznámkach ui-switch-checklist.md); staré UI ostáva na /legacy/ jedno vydanie ako záloha.
- 2026-12-09: projects as code (export, #/plan s apply).
- 2026-12-09: šablóny (gallery, deploy, admin správa) a env_parts v link editore — hotové, v `main`.
- 2026-12-09: image watches (zoznam, detail, formulár, hint na appke) — hotové, v `main`.
- 2026-12-10: verzia/schéma, read-only banner, stránka System s obnovou zálohy — hotové, v `main`.
- 2026-12-10: 2FA (Account), SSO tlačidlá na logine a správa providerov (Users), import z docker-compose (#/import).
- 2026-12-15: roly v projektoch a teams (Users), obmedzené API tokeny.
- 2026-12-15: rollouty, watches, checks, status pages, šablóny a apply podľa roly v projekte (`can.deployAny()`, `can.deploy(project)`).
- 2026-12-15: GitLab a Gitea/Forgejo spojenia (System → GitLab and Gitea, výber v AppForm cez `src.conn` = `gh:`/`git:`).
- 2026-12-16: Traces (#/traces): hľadanie traces (projekt, prostredie, app, service, názov spanu, chyby, dĺžka, čas), detail ako waterfall (strom spanov, rozbalenie atribútov), odkazy logy ↔ trace (v Logs odkaz *trace* pri riadkoch s `trace_id` a filter `trace`). Komponenty Tracing a Trace collector.
- 2026-12-16: secret stores v nastaveniach projektu; SAML providery a SCIM v Single sign-on (Users): ACS a entity ID na skopírovanie, metadata URL/XML, atribúty; Enable SCIM ukáže URL a token raz. Používatelia: odznaky `disabled` a `SCIM`, prepínač Disabled v úprave. Tímy zo SCIM majú odznak a členov len na čítanie, admin im dáva roly.
- 2026-12-16: canary a blue-green: v AppForm karta *New versions* pri každej service (stratégia, váha, automatické povýšenie po N sekundách). V detaile appky panel Canary počas nasadenia: stav canary inštancií, posuvná váha pre každú service, Promote a Abort s potvrdením.
- 2026-12-16: nové druhy v DbForm: ClickHouse, S3 storage (Garage), Meilisearch, NATS (popis, predvolená verzia a pamäť; pri S3 meno = bucket, aspoň 3 znaky). Druhy bez záloh majú namiesto karty Backups vysvetlenie a v detaile nemajú tab Backups. Prístupové údaje v detaile podľa druhu (access key, secret key, bucket, region, master key) s maskovaním tajných. V AppForm predvolená premenná linku podľa druhu a riadok „Also sets …“ pre sprievodné premenné; sekcia sa volá Databases and services. Šablóna Plausible.
- 2026-12-16: zálohy ClickHouse a S3 storage: v DbForm majú kartu Backups (s vysvetlením, čo záloha obsahuje) aj restore drill; nápoveda kontroly drillu podľa druhu (pri S3 prefix v buckete). Tab Backups v detaile ako pri ostatných databázach.
- 2026-12-17: repliky Postgresu: v DbForm pole Replicas (0-2) s vysvetlením a varovaním, že prvá replika reštartuje primár; varovanie z API (členovia na jednom uzle) ako toast. V detaile databázy karta Replicas: členovia (skupina, alokácia, uzol, rola, streaming, oneskorenie v bajtoch a sekundách), Promote a Resync s potvrdením (admin), v tabuľke inštancií skupina pri každej. Zdravie databázy počíta s počtom členov. V AppForm pri databáze s replikami prepínač Read-only URL s vlastnou premennou (predvolene `DATABASE_REPLICA_URL`).
- 2026-12-16: registre šablón (Templates): sekcia *Registries* pod galériou (zoznam so stavom: počet šablón, podpísané, kedy obnovené, chyba poslednej obnovy, preskočené šablóny; admin pridá/upraví/obnoví/odstráni). Galéria má sekciu na každý register (*From official*), karta ukazuje zdroj (built-in / custom / meno registra) a verziu; vstavané šablóny nahradené registrom sú skryté s poznámkou. Deploy a odkazy idú cez `ref` (`registry:name`).
- 2026-12-17: pooler pripojení (PgBouncer): v DbForm sekcia Connection pooler (prepínač, režim transaction/session s vysvetlením, veľkosť poolu, max. klientov). V detaile databázy riadok s režimom a službou `<id>--pool`, skupina `pool` v tabuľke inštancií. V AppForm pri databáze s poolerom prepínač „Through the pooler“ (link s `pooled`).
- 2026-12-18: automatický failover Postgresu: v DbForm pri replikách prepínač Automatic failover s vysvetlením (kto rozhoduje, fencing, stratené zápisy) a poľom Promote after (30-3600 s). V karte Replicas riadok s režimom failoveru (automatický po N s / manuálny) a posledné automatické failovery (kedy, z ktorého na ktorého člena, dôvod).
- 2026-12-18: repliky MySQL a MariaDB: sekcia Replicas v DbForm aj pre mysql/mariadb (text o GTID replikácii, kontrola verzie 8.0.26+ / 10.5+), Automatic failover a pooler zostávajú len pri Postgrese. Karta Replicas dostáva `kind`: pri mysql/mariadb píše „replicating“ namiesto „streaming“, oneskorenie len v sekundách a v dialógoch „transactions“ namiesto „WAL“. V mocku má `blog--production--db` (mysql) jednu repliku.
- 2026-12-18: uspávanie nečinných appiek: v AppForm pri web service s doménami blok „Sleep when idle“ (prepínač a výber času 5 min až 7 dní, vysvetlenie, že prvá požiadavka appku zobudí). V detaile appky čip „asleep“ / „sleeps after N“ a tlačidlá Sleep now a Wake. Stav zdravia `asleep` v zoznamoch. V nastaveniach projektu pri previews výber „Sleep after“. Udalosti `app_sleep` a `app_wake` v skupine Apps and databases. V mocku spí `shop--preview--web`.
- 2026-12-18: release čakajúci na databázy: karta Release ukazuje stav „Waiting for databases“ (ikona hodiniek) so zoznamom databáz, na ktoré čaká, a bez tlačidla Retry; release sa spustí sám, keď sú databázy hore.
- 2026-12-19: start timeout: v AppForm pri web service výber „Start timeout“ (predvolené 3 min, 5–30 min) s vysvetlením, že prvý deploy dostane aspoň 10 minút.
- 2026-12-19: statické stránky: v AppForm builder „Static site“ s poľami Build command, Output directory, Build image (len s príkazom), prepínač Single-page app a Redirects (riadky „/from /to [code]“ s kontrolou formátu).
- 2026-12-19: query insights pre Postgres: v detaile databázy karta Insights (deployer) s tabuľkou dotazov (prepínač Slowest / Most frequent / Most time, Reset statistics), najväčšie tabuľky, nepoužívané indexy a spojenia s Cancel query / Terminate (admin, potvrdenie v dialógu). V DbForm prepínač „Query insights“ s upozornením na reštart pri zmene. V mocku má štatistiky `shop--production--main`.
- 2026-12-19: druhé úložisko záloh: na stránke System sekcia „Second backup repository“ (nastavenie v dialógu, zoznam databáz, ktoré doň kopírujú, odstránenie len bez nich). V DbForm pri zálohách Keep weekly, Keep monthly a prepínač „Copy to the second repository“ (vypnutý s vysvetlením, kým úložisko nie je nastavené). Na karte Backups výber úložiska (prvé / druhé) pre zoznam aj obnovu a v súhrne retencia a „copied to the second repository“.
- 2026-12-19: nové druhy notifikačných kanálov: Microsoft Teams (URL workflow webhooku), Email (SMTP server, port, šifrovanie STARTTLS/TLS/None, používateľ a heslo len na zápis, From, To ako tagy), ntfy (server, téma, voliteľný token; pri úprave ukazuje, či je token nastavený) a PagerDuty (integračný kľúč). Pri každom krátka poznámka, ako sa správa (priority ntfy, incidenty PagerDuty, kde v Teams nájsť workflow).
- 2026-12-19: plánované škálovanie: v AppForm pri službe (bez volumes) sekcia Schedule: riadky s cronom a počtom inštancií (pri autoscale minimum–maximum), prepínač None (0 inštancií), časové pásmo. V detaile appky chip „scheduled N · M at <deň čas>“ s tooltipom (aktuálny záznam od kedy, ďalší záznam).
- 2026-12-19: rate limiting na edge: v AppForm v sekcii Access prepínač Rate limit (počet požiadaviek, okno sekunda/10 s/minúta/10 min/hodina, voliteľné cesty ako tagy). Na stránke Edge pri route chip „100/1m“ a pri obmedzených požiadavkách „· N limited“ (tooltip: 429 za poslednú hodinu).
- 2026-12-19: schvaľovanie deployov: stránka Approvals (#/approvals) s počtom čakajúcich v bočnom menu: čakajúce zmeny (súhrn, polia, kto a kedy, kedy vyprší, approvers tím) s komentárom a tlačidlami Approve / Reject, autor má Withdraw; pod tým rozhodnuté za 30 dní (stav, kto, komentár, chyba). Zmena, ktorá čaká, vráti z API chybu s `held`, formulár ostane otvorený a toast to povie. V detaile appky a databázy banner „A change waits for an approval“ s odkazom Review. V nastaveniach projektu karta Deploy approvals: prepínač pri každom prostredí a voliteľný approvers tím (návrhy z teams). Udalosti `approval_requested` a `approval_decided` v skupine Approvals. V mocku je `shop/production` chránené s dvoma čakajúcimi zmenami.
- 2026-12-19: deploy freezes: v nastaveniach projektu karta „Deploy freezes“ (zoznam okien: opakované cez cron + trvanie + časová zóna, alebo jednorazové od–do; prostredia, dôvod; Add window s formulárom, Remove), hore stav „production is frozen until …“ a „Next: …“. V detaile appky a databázy žltý banner „Deploys to X are frozen until …“; admin má prepínač „Override for my changes“, ktorý pridá `override_freeze=true` ku všetkým zápisom v tejto karte prehliadača. Ikona `lock`. V mocku má shop víkendové okno na production a sviatky, blog práve prebiehajúce okno „launch week“.
- 2026-12-19: história env: v detaile appky (Settings → Environment variables) rozbaľovacia „History“ s verziami (vN, kto, kedy, „current“, „restored vN“; čipy +pridané, ~zmenené, −odobraté kľúče, nikdy hodnoty) a tlačidlom Restore pri starších verziách. Modal ukáže, ktoré kľúče sa vrátia alebo zmiznú, a „Restore and deploy“ pošle PATCH `env_restore`. V mocku má každá demo appka tri verzie a zmeny cez formulár alebo PATCH pridávajú ďalšie.
- 2026-12-19: approvals: zmena, ktorej cieľ (appka, databáza, env group) sa medzitým zmenil, má v zozname varovanie „Changed since it was asked for…“ a tlačidlo „Approve anyway“ (posiela `force`). Git push v chránenom prostredí vytvorí čakajúce schválenie typu build (ikona hammer, „asked by git push“). V mocku je prvá čakajúca zmena stale a pribudol čakajúci build.
- 2026-12-19: CI deploys bez tokenu: v nastaveniach projektu karta „CI deploys without a stored token“ so zoznamom pravidiel (názov, GitHub Actions/GitLab/URL issuera, rola a TTL, čipy claimov, kedy a kto ho naposledy použil, Remove pre adminov), odkazom na príklad GitHub Actions workflowu (s Copy) a formulárom Add rule: výber CI systému (Choice), názov, audience alebo URL issuera, riadky claim = vzor s predvoľbami podľa systému (repository + ref, alebo project_path + ref), rola, TTL. Kontrola, že repozitár (alebo sub/owner/project path) je pripnutý na hodnotu. V mocku má shop pravidlo web-main.
- 2026-12-19: passkeys a aktívne relácie: na Account karta Passkeys (zoznam s názvom, „synced“, pridaný/použitý; Add passkey s názvom, pri starej relácii si vypýta heslo; premenovanie, odstránenie) a karta Sessions (prehliadač a OS z user agenta, adresa, spôsob prihlásenia, kedy prihlásený a aktívny, „this browser“; Revoke, „Sign out all other sessions“). Na logine tlačidlo „Sign in with a passkey“ a pri kóde 2FA „Use a passkey instead“. V Users v úprave používateľa riadok s počtom passkeys a „Remove passkeys“, rozbaľovacie Sessions so „Sign out everywhere“; v zozname počet passkeys. Ikona `fingerprint`.
- 2026-12-19: proxy: na stránke databázy v karte Connection blok „From your machine“ s príkazom `flotila proxy p/e/db` (kopírovanie) a lokálnou adresou podľa druhu databázy (pri pooleri tip na `-pool`). V detaile appky na karte Shell pod terminálom „Reach a service from your machine“ s príkazom pre každú službu s portom.
- 2026-12-19: podpisy obrazov: v nastaveniach projektu karta „Image signatures“ (štít): prepínač „Require signed images“ s čipmi prostredí (žiadne = všetky), prepínač „Sign the images flotila builds“, kľúč projektu (`flotila`, Copy a príkaz `cosign verify`), zoznam dôveryhodných kľúčov (meno, začiatok PEM, Remove) a formulár Add key (meno, `cosign.pub`), **Save signature policy**. Pod ňou karta „Check an image“ (obraz → podpísaný kým a digest, alebo chyba). V Config tabe appky riadok Signature (kto podpísal, pripnutý digest). V mocku sa obrazy s `acme`/`ghcr.io` overia.
- 2026-12-19: placement: v karte služby (formulár appky) pod objemami „Node pool“ (výber z `GET /api/pools` s počtom pripravených uzlov a autoscalingom; pri poole required/preferred) a „Spread instances“ (cez uzly / zóny / bez rozkladania). Vo formulári databázy „Node pool“ (pri úprave zamknutý: dáta sú na uzle poolu). Na stránke Cluster v hlavičke Nodes čipy poolov s počtom uzlov, keď je poolov viac.
- 2026-12-19: log drains: v nastaveniach projektu karta „Log drains“ (pod Secret stores): zoznam drains (názov, druh Loki/Datadog/Better Stack/Syslog/HTTP, URL, rozsah prostredia · appky · úroveň, „paused“; stav za 15 min: odoslané, chyby, zahodené, počet nodov a posledná chyba), „Send test“ pre deployerov, Edit a Delete pre adminov. Formulár: názov, cieľ, URL s nápovedou podľa druhu, site (Datadog), tenant (Loki), prihlásenie (user a heslo / bearer token / nič; uložené hodnoty sa nezobrazujú, prázdne ich nechá), výber prostredí (čipy), appky, úroveň riadkov, Paused. Varovanie, ak kolektor chýba alebo beží zo starého job súboru, s odkazom na Components. V mocku má shop drains grafana (Loki, production) a datadog (warn, appka web, s chybou 403).
- 2026-12-19: upgrade databázy na novú hlavnú verziu: na Overview databázy (postgres, mysql, mariadb; admin) karta „Upgrade to a new major version“ s tlačidlom Upgrade… Modal: nová verzia (predvolená najnovšia, napr. 18-alpine), názov novej databázy (predvolený `<názov>-<verzia>`, mení sa s verziou, kým ho používateľ neprepíše), „Switch the apps once the check passed“ a varovanie o zápisoch počas kópie. Po spustení prejde na novú databázu: hore karta „Upgrading from X (16 → 17)“ s krokmi (záloha, štart, kópia a počty riadkov, ready, switched) so spinnerom pri aktuálnom, rozbaľovacia tabuľka tabuliek s počtami riadkov v starej a novej (rozdiely červene), log kópie počas behu alebo po chybe; po „ready“ sa zobrazí „Point apps here“ s predvyplneným zdrojom. V mocku upgrade prebehne za ~16 s.
- 2026-12-19: right-sizing: karta „Right-sizing“ v nastaveniach projektu a na tabe Metrics appky (pozri vyššie). V mocku má každá služba vymyslené využitie podľa mena (časť malá, časť veľká, náhľady bez dát), Apply prepíše CPU a pamäť služby.
- 2026-12-19: overenie po nasadení: v AppForm v karte *New versions* (len služby s portom) prepínač „Verify after deploy“. Má polia path, status, body contains, for, every a failed rounds in a row, plus checkbox „Roll back on failure“. V detaile appky karta overenia (pod bannerom zmrazenia, nad Canary): stav (Waiting / Verifying / Verified / Verification failed / Failed and rolled back / Superseded / Not verified) s verziou a dôvodom, pre každú službu počet kôl, či prechádza a posledná odpoveď. Úspech zmizne po hodine, zlyhanie zostane. V mocku má verify demo appka shop/production/api; uloženie appky s verify spustí overenie, ktoré prejde, a s body `fail` sa vráti späť.
- 2026-12-19: politiky (guardrails): v nastaveniach projektu karta „Policies“ (zoznam s odznakom deny/warn, prostredia a pravidlá v jednom riadku; Add policy / Edit s formulárom: meno, Refuse it / Warn, prostredia ako čipy, povolené registre, prepínače A tag not latest, Pinned by digest, Verified deploys, Backups, čísla min. inštancií, max CPU a pamäť). Pod zoznamom „Breaking the policies now“ s odkazmi na appky a databázy (deny červeno, warn žlto), alebo zelené „Every app and database here follows the policies“. Na stránke System karta „Global policies“ (prostredia sa píšu textom). Po uložení appky alebo databázy sa varovania warn politík ukážu ako toast „Policy warning: …“. V mocku má shop politiky production a small, globálna je tags (warn).
- 2026-12-19: dáta v náhľadoch PR: v karte „Pull request previews“ v nastaveniach projektu pod poliami zoznam „Data in the preview's databases“, jeden riadok na databázu zdrojového prostredia: výber Empty / Latest backup of <env> (s poľom „No older than“, predvolene 7d; pre meilisearch a nats zakázané) / Seed command (výber appky a príkaz, uloží sa ako `sh -c`). V detaile databázy v prostredí pr-N na Overview karta „Preview data: Filled / Restoring the backup / Seeding / Not filled“ so zdrojom, snapshotom alebo behom (odkaz na Runs appky) a dôvodom; kým beží, obnovuje sa každé 4 s. V mocku má shop prostredie pr-412 s databázou main naplnenou zo zálohy staging.
- 2026-12-19: flotila init / aplikácie z nahraného adresára: v AppForm pri „Deploy from“ tretia možnosť „Local directory“ (ikona upload, „flotila deploy -dir“). Nemá repozitár, vetvu, token, spojenie ani config file, iba builder, Dockerfile, kontext a statický web; namiesto repozitára je info s príkazom `flotila deploy -a … -dir .` (alebo `flotila init`). Po uložení toast „Saved: the first flotila deploy -dir builds and deploys it“. Mock vracia `waiting: upload`.
- 2026-12-19: GitHub deployments: v detaile appky z GitHub spojenia pri „Repository“ odkaz „deployments on GitHub“ na stránku prostredia v repozitári. V karte GitHub spojení text spomína deployments aj nové oprávnenie.
- 2026-12-19: rotácia hesla databázy: prepínač vo formulári DB a karta „Password rotation“ na Overview DB (pozri vyššie). V mocku má rotáciu shop/production/cache (redis, every 30d) s dvoma behmi; Rotate now prejde hneď a 20 s ukazuje grace periódu.
- 2026-12-19: just-in-time prístup: stránka Access (#/access, v bočnom menu pod Approvals, odznak s počtom vlastných aktívnych elevácií): formulár „Ask for access“ (projekty s politikou access, rola deployer/admin, hodiny do max_hours, dôvod, pri povolenom break glass checkbox a tlačidlo sa zmení na červené „Break glass“), „Waiting“ (approve/reject s poznámkou pre rozhodujúcich, cancel pre autora), „In force“ (kto, rola, do kedy, kto schválil; Revoke, autor má „End now“), história 30 dní. V nastaveniach projektu karta „Just-in-time access“ (prepínač, najdlhšia žiadosť v hodinách, approvers tím, break glass s varovaním). Udalosti v skupine Access. V mocku má shop politiku (8 h, tím release, break glass), jedna žiadosť čaká, jedna platí, jedna zamietnutá; vlastná žiadosť sa po 8 s schváli.
- 2026-12-19: audit hash chain: na stránke Events pre adminov pod hlavičkou karta integrity: „Chain intact · N events (#od–#do), head <12 znakov>“ so štítom, alebo červené „The chain is broken“ s prvými 5 zlomami (#seq: dôvod); tlačidlá Verify a „Export JSON lines“ (stiahne `flotila-events-<dátum>.jsonl`). Overenie sa spustí pri otvorení stránky. Mock vracia intaktný reťazec.
- 2026-12-19: SLO: v AppForm pri webovej službe s doménou blok „Service level objectives“ (okno 7d/28d, dostupnosť v %, latencia ako percentil pod hranicou v ms z bucketov edge). V detaile appky na tabe Metrics karta pre každú službu s SLO: zostávajúci rozpočet ako merač (zelený, oranžový pod 25 %, červený pri vyčerpaní), burn rate za 5m/30m/1h/6h s vyznačením fast/slow burn, „budget lasts“ a graf burn rate za okno. Na Overview zoznam služieb s SLO, najhorší rozpočet prvý, s odkazom na appku. V mocku majú SLO shop/production web a api (api míňa rozpočet rýchlo).
- 2026-12-19: WAF na edge: v AppForm v sekcii Access (teraz „redirects, IP allowlist, rate limit, firewall, basic auth“) blok Web application firewall: Mode (Off / Detect (log only) / Block), pri zapnutom paranoia level 1-4 a Exclude rules ako tagy (ID pravidiel). Na stránke Edge pri route chip „WAF block“ (zelený) alebo „WAF detect“ (sivý) s tooltipom; pod routes sekcia „Web application firewall“ (len keď má niektorá route WAF): výber domény, Refresh, tabuľka domén (Blocked červeno, Would block oranžovo, Matched, najčastejšie pravidlá ako čipy s ID a počtom, správa v tooltipe) a zoznam posledných požiadaviek (stav, doména, URI, klient, skóre, čas), klik rozbalí pravidlá s ich správou a dátami. V mocku shop production web blokuje (XSS, SQLi, LFI), staging v detect móde.
- 2026-12-19: odhad nákladov: v nastaveniach projektu pod Quota and usage karta „Cost estimate“. Tri dlaždice: Reserved per month (s rozpisom CPU/memory/volumes), Used per month (s % z rezervovaného, bez metrík pomlčka) a Right-sizing would change (zelené „−X“ pri úspore, oranžové „+X“, keď by sa služby zväčšili; tlačidlo „see below“ posunie na Right-sizing). Pod nimi tabuľka prostredí (keď je ich viac) a tabuľka appiek a databáz (najdrahšie prvé, 8 a „Show N more“) s rezerváciou, cenou a použitím; dole riadok s cenami. Admin: Set/Edit prices (modál: mena, CPU a pamäť buď cena za jednotku, alebo „From a server's price“ s názvom, mesačnou cenou, GHz a GB a vypočítanými jednotkovými cenami; cena za GB volume a predpokladaná veľkosť volume; Remove prices). Bez cien text, že ich nastavuje admin. V mocku ceny zo servera 4 vCPU / 16 GB za 32 EUR.
- 2026-12-19: podpisy bez kľúča (Sigstore): v karte „Image signatures“ pod kľúčmi sekcia „Trusted identities“: zoznam (issuer, regexp subjektu, Remove) a formulár (issuer s predvoľbami GitHub Actions, GitLab CI, Google alebo Other s URL, regexp subjektu), riadok so stavom trust rootu (verzia, kedy stiahnutý, zdroj). Check an image ukáže aj identitu a issuera. V mocku sa obrazy z `ghcr.io` overia ako keyless, keď sú nastavené identity.
- 2026-12-19: GitOps: v nastaveniach projektu karta „GitOps“ hneď pod environments. Bez nastavenia text a (admin) tlačidlo „Follow a file“. S nastavením: stav (pending/In sync/Differs from the file/waiting/Failed, farebný čip), commit s odkazom, kedy kontrolované a aplikované, zdroj (repo · vetva · súbor alebo URL), režim a rola; chyba v červenom boxe; pri drift/waiting zoznam zmien plánu (akcia, druh, ID, polia, stav) s tlačidlom „Apply the file“ (admin, režim apply); „Recent runs“ (výsledok farebne, počet zmien, commit, kto). Tlačidlá Sync now (deployer) a Edit (admin). Modál: kde je súbor (GitHub / GitLab or Gitea / URL ako Choice karty), pripojenie, repo s datalistom repozitárov pripojenia, vetva, súbor; režim Plan only/Apply, Apply as deployer/admin, Check every, prepínače Self-heal (len apply), Prune, Paused; „Stop following“. Karta sa obnovuje každých 30 s (3 s počas kontroly). V mocku shop sleduje acme/infra s driftom, blog URL v režime plan.
- 2026-12-19: prihlásenie cez flotila na edge: v AppForm v sekcii Access (teraz „redirects, IP allowlist, rate limit, firewall, sign-in, basic auth“) prepínač „Sign in with flotila“ s popisom (len používatelia projektu, hlavička X-Flotila-User); po zapnutí dve polia s tagmi „Only teams“ a „Only users“. Zapnuté spolu s basic auth = chyba „pick one“. Na stránke Edge pri route chip „sign-in“. Po prihlásení s `?next=/_flotila/auth/start?…` (uložené v sessionStorage, prežije aj SSO) sa UI vráti na tú adresu a odtiaľ na appku. V mocku má sign-in analytics plausible (tím marketing).
- 2026-12-19: používatelia DB pre každú appku: v AppForm v sekcii Databases pri zapnutom linku na postgres/mysql/mariadb riadok „User“ so selectom (Shared (full access) / Own user: owner / read and write / read only) a vysvetlením pod tým; s vlastným používateľom sa skryje prepínač poolera. Na stránke databázy karta „Users per app“ (len pre postgres/mysql/mariadb): zoznam appiek s menom používateľa a rolou (owner zvýraznený), inak text o zdieľanom používateľovi. V mocku shop production main: web owner, api readwrite, cron readonly.
- 2026-12-19: dočasné prostredia: v module „Add environment“ pri kopírovaní pole „Remove after“ (Keep it / 2 hours … 7 days) a ak má projekt previews.data, prepínač „Fill databases like previews“. Výsledok kopírovania ukáže, kedy sa prostredie zmaže, a stav dát. V zozname prostredí čip so zostávajúcim časom (oranžový; červený „removal failed“ s chybou v tooltipe; „removing…“) a tlačidlo „Extend“ (pri dočasnom) alebo „Expire“ (pri trvalom): modál s výberom času od teraz a pri dočasnom „Keep for good“. V mocku je shop/preview dočasné (5 h).
- 2026-12-19: DORA metriky: v nastaveniach projektu pod „Cost estimate“ karta „Delivery performance“ so selectom okna (7/30/90 dní). Štyri dlaždice: Deployment frequency (za deň alebo týždeň, počet deployov), Lead time for changes (medián, počet buildov), Change failure rate (%, failed a rolled back), Time to restore (priemer, počet incidentov); každá s čipom hodnotenia (elite zelený, high accent, medium oranžový, low červený) a trendom oproti predchádzajúcemu oknu (zelený, keď sa zlepšilo). Pod nimi stĺpce deployov po týždňoch (zlyhané červeno navrchu, title s detailom) a tabuľka prostredí. Bez deployov text „No deploys in the last N days“. V mocku vypočítané z počtu dní.
- 2026-12-19: rozpočty nákladov: v karte „Cost estimate“ pod tromi dlaždicami blok „Monthly budget“. Bez rozpočtu text o alerte `budget` a (admin projektu) tlačidlo „Set a budget“. S rozpočtom riadok s bázou (reserved/used) a prahmi, pre projekt a každé prostredie s rozpočtom merač (zelený, oranžový po dosiahnutí prahu, červený od 100 %, značky prahov pod 100 %) a text „X of Y · Z %“. Modál: suma za celý projekt, „Forecast from“ (reserved/used), sumy pre prostredia (bez preview), prahy v percentách oddelené čiarkou; „Remove budget“. V mocku má shop rozpočet 60 a production 40.
- 2026-12-19: nahrávanie terminálu: v termináli appky/databázy po pripojení riadok „[this session is recorded: input and output]“. Na stránke Security (len admin) karta „Terminal sessions“: stav nahrávania (on/off s dôvodom), pole „Keep (days)“ so Save, filter podľa projektu, zoznam relácií (kedy, kto, appka/databáza, projekt, trvanie, detail; Play a stiahnutie .cast, alebo „not recorded“). Play otvorí modál s prehrávačom (xterm, Play/Pause, posuvník na skok, čas, rýchlosť 0.5–8×, „Show typed input“). V nastaveniach projektu pod Just-in-time access karta „Require terminal recording“ s prepínačom (admin projektu). V udalostiach typ terminal_session v skupine Access. V mocku tri relácie (jedna bez nahrávky) a ukážková nahrávka.
- 2026-12-19: mapa služieb: v nastaveniach projektu hneď pod Environments karta „Service map“ so selectom prostredia (bez preview) a pri zapnutom tracingu aj okna („calls over 1h“). Graf v stĺpcoch: Edge vľavo, appky podľa hĺbky volaní, databázy, externé hosty (prerušovaný rámik) vpravo; uzol má ikonu, meno, farebnú bodku stavu a riadok so službami (bežiace/žiadané) alebo druhom databázy. Hrany: route (accent), database link (šedá), env reference (čiarkovaná), traced calls (bodkovaná modrá, hrubšia podľa počtu volaní, červená od 5 % chýb); hover zvýrazní hranu a pod grafom vypíše detail. Klik na appku/databázu otvorí jej stránku. Legenda pod grafom a poznámka, keď tracing nebeží. V mocku shop: web → api (reference aj trace), api → main, api → api.stripe.com (6.5 % chýb, červená), cron → smtp.
- 2026-12-19: rozšírenia Postgresu: v DbForm pri postgrese namiesto prepínača pgvector fieldset „Extension“ s radio voľbami None / pgvector / PostGIS / TimescaleDB (popis, obraz a podporované verzie Postgresu pri každej; verziu mimo rozsahu odmietne API). Po uložení sa voľba zamkne (rozšírenie sa nedá odobrať ani zmeniť). Mock odmieta dve rozšírenia a verziu mimo rozsahu obrazu.
- 2026-12-19: overovanie domén: na stránke Edge sekcia „Domain verification“ (admin): prepínač „Require verified domains“ (pri zapnutí confirm a upozornenie, že domény v použití sa zapíšu ako grandfathered), pole „Free suffixes“ (mono, oddelené medzerou), od kedy a kto zapol. V nastaveniach projektu karta „Domains“ (ikona globe) hneď nad GitOps: čip verification required/off, text o wildcarde a voľných sufixoch; admin „Add domain“ (inline formulár, example.com alebo *.example.com). Zoznam claimov: doména, čip verified (zelený; „in use before verification“ pri grandfathered) alebo pending (oranžový), pri pending box s TXT záznamom (Type/Name/Value s kopírovaním) a tlačidlo Verify (toast s chybou, keď záznam ešte nie je), chyba z poslednej kontroly červeno, „used by“ appky, Remove. Dole zoznam domén v použití bez claimu. V mocku je overovanie zapnuté (free apps.example.com), shop má grandfathered shop.example.com, overený *.shop.example.com a pending shop.example.org, ktorý sa overí na druhý pokus.
- 2026-12-20: build cache: v AppForm pri zdroji z gitu/uploadu checkbox „Reuse the build cache“ (predvolene zapnutý; vypnutý = `source.cache: false`). V dialógu „New build“ checkbox „Rebuild without the cache“ s vysvetlením (len ak appka cache používa). V zozname buildov pri builde bez cache riadok „Rebuilt without the cache“; v logu buildu riadok `flotila: build cache …` a kroky `CACHED`. V mocku má build #5 `cache: fresh` a log ukazuje `#5 CACHED`.
- 2026-12-20: zálohy volumes: v AppForm v sekcii Backup nová voľba „Service volumes“ (každý volume cez restic; bez poľa source, s vysvetlením; chyba, ak žiadna služba nemá volume). Na tabe Backups appky tlačidlo „Back up now“, pri snapshote čip so službou, v potvrdení „Into the volumes of service …“ a upozornenie, že sa služba zastaví a znovu spustí. Počas obnovy modrý pruh „Service … is stopped while its volumes are restored …“. V mocku má ghost appka zálohu `volumes` a snapshoty so službou ghost.
- 2026-12-20: heartbeat checky: vo formulári checku tretí typ „Heartbeat (pinged)“ s vysvetlením, poľom „Expected every“ (čipy 5 min / hourly / daily / weekly) a „Grace“; bez URL a timeoutu. Na stránke checku pri heartbeate riadok „heartbeat, expected … · grace … · next ping due …“ (prípadne „running since …“), karta „Ping URL“ s kopírovaním, vysvetlením /start a /fail, príkladom crontabu a tlačidlom „New URL“ (potvrdenie, stará URL prestane fungovať). Bez „Run now“, graf sa volá „Run time“. V zozname Uptime riadok „heartbeat · expected …“. V mocku shop/nightly-export.
- 2026-12-20: log alerty: v module pravidla alertu nový druh „Log lines“ (bez vstavaného pravidla). Pri ňom fieldset „Log lines to count“: Containing (text), Level (Any/Error/Warning or worse/Info or worse), Within (minutes), Service (len s vybranou appkou). Prah sa volá „Threshold (lines)“. V tabuľke pravidiel sa namiesto „for …“ zobrazí popis riadkov („“payment declined” · error+ · in 10 min“) a pri rozsahu aj služba. V mocku pravidlo shop-payment-errors a záznam v histórii so vzorovým riadkom.
- 2026-12-20: dočasné prístupy do DB: na stránke postgres/mysql/mariadb databázy (Overview, pod Users per app, deployer) karta „Temporary credentials“: aktívni používatelia (meno, rola, kto, kedy, dôvod, koľko zostáva, Revoke), formulár rola (readwrite len admin), dĺžka 15 min–1 deň, dôvod a „Create“; modál s heslom raz (Copy pri user, password, URL) a príkazom `flotila db connect`. V Access policy projektu prepínač „Temporary database credentials only with access in force“. V mocku má databáza `…--db` jeden aktívny prístup.
- 2026-12-20: deploy hooky: v detaile appky (Settings) karta „Deploy hooks“ (okrem upload-only appiek): zoznam hookov (názov, kto a kedy vytvoril, posledné volanie: akcia, stavový kód farebne, čas, chyba), formulár „New hook“ s názvom a mazanie s potvrdením. Po vytvorení modál s URL (Copy) a ukážkami `curl` podľa typu appky (tag/redeploy alebo build/ref); URL sa už nikdy neukáže. V mocku má `shop--prod--api` dva hooky (jeden zastavený freezom).
- 2026-12-20: SQL konzola: v detaile databázy (postgres, mysql, mariadb, redis) karta „Console“ (deployer): textarea na dotaz (Ctrl+Enter spustí), pod ňou poznámka o read-only režime, tlačidlo Run a história posledných 10 dotazov v selecte. Admin projektu má prepínač „Allow writes“ s varovaním. Výsledok ako tabuľka so sticky hlavičkou (počet riadkov, čas, „truncated“, štítok write) a „Copy CSV“; chyba databázy v červenom bloku. V mocku pevné výsledky, zápis bez prepínača vráti chybu oprávnenia.
- 2026-12-20: S3 prehliadač: v detaile s3 služby karta „Browser“ (deployer): select bucketu (pri viacerých), drobčeková navigácia priečinkov, tabuľka priečinkov a objektov (veľkosť, vek), Download a Delete (potvrdenie v dialógu; priečinok zmaže všetko pod ním), Upload viacerých súborov do aktuálneho priečinka a „Size“ so súčtom objektov a veľkosti. V mocku `shop--production--uploads` s pár objektmi v pamäti.
- 2026-12-20: on-call: v navigácii „On-call“ (ikona zvonček) za Uptime, aj v palete príkazov. Stránka má štyri časti. Incidents: otvorené incidenty (bodka podľa stavu, udalosť, appka, detail, úroveň a čas ďalšej, kto bol zavolaný), Acknowledge/Resolve pre deployera, rozbaliteľný Log, prepínač „Show resolved“. Schedules: karta na rozvrh s tým, kto má službu a dokedy, „Next 14 days“ ako farebný pás so zoznamom zmien, Override (deployer: kto, od, do; zoznam overridov s odstránením), Edit/Delete (admin projektu) cez modál ScheduleForm (projekt, meno, časové pásmo, vrstvy: ľudia v poradí ako čipy, začiatok, dĺžka zmeny s Daily/Weekly, dni a hodiny). Escalation policies: úrovne ako riadky („2. after 15 min: user eva, channel ops-slack“), ktoré pravidlá ich používajú, modál PolicyForm (úrovne s oneskorením a cieľmi schedule/user/channel, opakovanie 0-5). Acknowledge links (admin): adresa flotily pre odkazy v správach s tlačidlom „Use <origin>“. V Account karta „On-call contact methods“ (email cez emailový kanál, Slack, Discord, Teams, Telegram, ntfy, webhook; uložené URL sa neukazujú), Save a „Send a test“. V Alerts pri pravidle select „Escalation policy“ a v tabuľke „pages <policy>“. V mocku rozvrh shop--primary, politika shop--urgent, otvorený a vyriešený incident.
- 2026-12-20: rozdiel deployov: v detaile appky karta „Deploys“ so zoznamom deployov (číslo, kedy, image, build a commit, štítok current, počet zmien); rozkliknutie ukáže zmeny nastavení oproti predošlému (cesta, added/removed/changed, z → na; env len „value changed“) a commity medzi nimi z pripojenia repozitára, plus „Compare with current“ (čo by zmenil návrat k tomu deployu, pri staršom kóde „These commits are rolled back“). V dialógu Deploy staršieho buildu rovnaký rozdiel oproti aktuálnemu deployu a v Approvals pri zmenách appky a buildoch „Show changes“. V mocku tri deploye na appku, pri git appkách s commitmi.
- 2026-12-20: prečo deploy zlyhal: v detaile appky nad kartami červený (zlyhal) alebo žltý (zatiaľ nie je zdravý) panel „Why the deploy failed“ / „The deploy cannot start“ / „The deploy is not healthy yet“ so štítkom druhu (No room, Image, Out of memory, Crash, Health check, Deadline), verziou a službou, jednou vetou príčiny, „Hint:“ a rozbaľovacími posledným riadkami logu; obnovuje sa každých 10 s, keď je všetko v poriadku, nezobrazí sa. Rovnaký panel pri rozkliknutom deployi v karte Deploys pre jeho verziu. V mocku padá plausible na chýbajúcom SECRET_KEY_BASE.
- 2026-12-20: maskovanie dát: vo formulári databázy (postgres/mysql/mariadb) sekcia „Data masking“ s pravidlami (tabuľka, stĺpec, pravidlo null/fixed/email/hash/name/phone/truncate, pri fixed hodnota), pridanie a odstránenie riadkov a tlačidlo „Check against this database“, ktoré ukáže počet dotknutých riadkov a varovania. Karta s plnením kópie (PreviewData) sa ukazuje na každej databáze, keď je záznam: stav masking, počet pravidiel, štítok clone. V dialógu obnovy zálohy z inej databázy checkbox „Mask the data after the restore“. V mocku pravidlá na shop--production--main.
- 2026-12-20: dáta zväzkov v náhľadoch: v nastaveniach náhľadov pod databázami sekcia „Data in the preview's volumes“ pre appky zdrojového prostredia so zálohou zväzkov (Empty / Latest backup of <env>, „No older than“, odkaz „Show sizes“ načíta veľkosť poslednej zálohy každej služby) a zaškrtávanie služieb (nezaškrtnuté začnú prázdne). Na stránke appky nad kartami panel „Preview data“ (rovnaký komponent ako pri databáze) so službami filled / restoring / waiting / skipped a veľkosťou. V mocku shop pr-412 s naplnenou službou web a vynechaným workerom.
- 2026-12-20: návštevnosť: v detaile appky s doménou karta „Traffic“ (ikona chart): prepínač 1h/6h/24h/7d, výber služby (pri viacerých s doménou), domény; štyri dlaždice (Requests s podielom botov, Server errors %, Latency p95 s p50/p99, Sent), graf „Requests by status class“ (TimeChart, legenda 2xx–5xx) a tabuľky Top paths (s 5xx), Status codes, Referrers, User agents (štítok bot), Client IPs (len admin projektu), Methods, každý riadok s pruhom podielu. Bez centrálnych logov alebo access logu vysvetlenie s odkazom na Components/Edge. Na stránke projektu karta „Traffic“ (1h/24h/7d, appky s požiadavkami, 5xx, p95, odoslané, odkaz na Traffic appky). Na stránke Edge v nastaveniach prepínač „Access log“. V mocku vymyslené čísla podľa id appky.
- 2026-12-20: týždenný súhrn projektu: v nastaveniach projektu karta „Digest“ (ikona graf) s prepínačom; pri zapnutí frekvencia Weekly/Daily, deň (pri týždennom), hodina 00:00-23:00, časové pásmo (predvolené z prehliadača) a kanály ako čipy (globálny admin vidí existujúce kanály okrem PagerDuty ako „+ názov“). Tlačidlá Preview (modál s HTML náhľadom e-mailu v sandboxovanom iframe, rozbaľovacím textom pre chat a časom posledného odoslania), Send now (keď je digest uložený) a Save digest; meniť ho môže admin projektu. V mocku náhľad so všetkými časťami.
- 2026-12-20: kontroly zdravia platformy: na stránke Cluster pod súhrnom karta „Health“ so stavom (OK/Warning/Failing), počtami, časom kontroly a tlačidlom „Check now“. Problémy sú hore (ikona podľa stavu, názov, kategória, zistenie, zoznam dotknutých položiek, „Fix:“ s radou a odkaz Docs); prechádzajúce kontroly sú zbalené pod „N passing checks“. V mocku varovania pre disk, zálohy, komponenty a 2FA a zlyhaný certifikát.
- 2026-12-20: maskované dumpy: na karte „Dumps“ databázy s pravidlami maskovania checkbox „Masked“ (predvolene zapnutý; odškrtnúť ho môže len admin projektu, inak je zakázaný s tooltipom) a vysvetlenie, že pravidlá bežia na dočasnej kópii v dump jobe; v zozname dumpov štítok „masked“. Karta číta odpoveď ako {dumps, masking, can_unmask} (najnovší prvý). V mocku shop--production--main s maskovaným dumpom.
- 2026-12-20: porovnanie a povýšenie prostredí: v nastaveniach projektu pod Environments karta „Compare and promote“ (ikona layers) s výberom dvoch prostredí a tlačidlom na prehodenie; súhrn (same/different/only in …), tabuľka appiek so stavom, štítkom „image“, obrazom a commitom/vetvou oboch strán (odkazy na appky) a rozbaľovacím zoznamom rozdielov (env kľúče len „values differ“, nikdy hodnoty), pod ňou tabuľka databáz s rozdielmi. Tlačidlo Promote pri appke a „Promote all that differ“ otvoria modál s prepínačmi Image a Resources, voľbou env kľúčov (leave out / add, empty / add with values) a náhľadom (dry run) toho, čo sa zmení; po povýšení výsledok pre každú appku (promoted, pending approval s odkazom na Approvals, failed s dôvodom). V mocku shop staging → production.
- 2026-12-20: poradie štartu služieb: vo formulári appky pri každej službe sekcia „Start after“ s čipmi ostatných webových služieb a pripojených databáz (ikona globe/db); kliknutím sa zapne, pri zapnutom výber healthy/started. Kontrola cyklu priamo vo formulári („These services would wait for each other forever“). Vysvetlenie zlyhaného nasadenia má nový druh „Depends on“. V mocku shop production web: worker čaká na web, main a cache (started).
- 2026-12-20: veľkosť zväzkov: v detaile appky so zväzkami pod službami a v detaile databázy karta „Volume sizes“ (zväzok, uzol, veľkosť, rast za deň, 30-dňový sparkline, „not measured yet“, upozornenie na zlyhané meranie). V „Quota and usage“ projektu pri Volumes zmeraná veľkosť, v tabuľke prostredí veľkosť a zoznam „Largest volumes“. Na stránke Cluster karta „Volumes“ (disky uzlov s pruhom, voľné miesto, zväzky, rast, „full in about N days“, najväčšie zväzky, tlačidlo „Measure now“). V Alerts druh „Volume high“ s prepínačom Growth (GB a day). V Costs text o meraných veľkostiach. V mocku vymyslené veľkosti a história podľa mena zväzku.
- 2026-12-20: odznaky stavu: v nastaveniach projektu karta „Status badges“ (admin) so zoznamom odznakov (náhľad v štýle shields so štítkom a aktuálnou hodnotou, čo ukazuje, kto a kedy, tlačidlo Revoke s potvrdením) a tlačidlom „New badge“: výber App / Uptime check / Status page, cieľ z projektu, hodnota (deploy state, version, uptime 24h/7d/30d/90d, up/down, overall state), vlastný štítok a živý náhľad. Po vytvorení modál s URL (len raz), Markdownom a HTML, každé s kopírovaním. V mocku tri odznaky v projekte shop.
- 2026-12-20: mesačné reporty nákladov: na stránke projektu pod odhadom nákladov karta „Monthly cost reports“ (len admin projektu) s výberom mesiaca, štítkom Final/So far, obdobím a počtom vzoriek; dlaždice Reserved, Used (zo vzoriek s metrikami) a Budget (percento, skutočnosť, prognóza na začiatku mesiaca), tabuľky prostredí (s rozpočtom) a appiek/databáz (priemerné inštancie, CPU, pamäť, zväzky), poznámky a tlačidlá „This month now“ (bežiaci mesiac s čerstvou vzorkou) a „CSV“ (stiahnutie). V Digest checkbox „Also send each month's cost report on the 1st“. V mocku šesť mesiacov podľa appiek projektu, s rozpočtom a CSV.
- 2026-12-20: appka ako šablóna: v hlavičke detailu appky tlačidlo „Save as template“ (ikona template) otvorí modál s menom a titulkom šablóny, voľbou pre každý env kľúč (input / secret (generated) / leave out, tajné podľa mena predvolene generované), pre admina projektu checkbox „Current values as the inputs' defaults“ a živým náhľadom: tabuľka vstupov (domain, input, generated, literal; required), poznámky o vynechanom (tcp_port, basic_auth) a YAML s kopírovaním. Admin uloží šablónu (aj s „Replace“) a prejde na Templates; ostatní len skopírujú YAML. V mocku shop production web s databázami main a cache.
- 2026-12-20: branding stavových stránok: v nastaveniach stavovej stránky rozbaľovacia sekcia „Branding“ so živým náhľadom hlavičky verejnej stránky (favicon v karte, logo, odkazy vo farbe akcentu, čiara pod hlavičkou, titulok, banner a pätička, svetlá/tmavá podľa témy); logo a favicon cez None/Upload/URL (nahratie PNG, JPEG, WebP, SVG s kontrolou typu a veľkosti, „not saved yet“), akcentová farba výberom aj #rrggbb, téma Auto/Light/Dark, až 5 odkazov (https/mailto s kontrolou) a pätička. V mocku stránka shop s fialovým akcentom, dvoma odkazmi a pätičkou.
- 2026-12-20: kontroly z edge uzlov: vo formulári kontroly (HTTP/TCP) voľba „Run from“ (Control plane, Every edge node) a pri viacerých miestach „Down when“ (any/most/every place fails). V detaile kontroly v podnadpise odkiaľ beží a kedy je dole, karta „Locations“ (riadok na miesto: stav, „not reporting“, uptime 24 h a 30 dní, odozva, posledný beh, chyba a počet zlyhaní za sebou), v grafe odozvy séria na miesto, v posledných behoch stĺpec s miestom, banner „Down“ menuje zlyhané miesta; „Run now“ len keď beží aj z control plane. V zozname kontrol počet miest a pri výpadku zlyhané miesta pred chybou. V mocku storefront z control plane a troch edge uzlov (edge-sgp-1 zlyháva, väčšina prechádza).
- 2026-12-20: kvóta veľkosti zväzkov: v karte „Quota and usage“ projektu šiesta dlaždica „Volume size“ (namerané GB z posledného hodinového merania oproti limitu `volume_gb`, pruh, poznámka „measured hourly“ a koľko zväzkov ešte nie je zmeraných a počíta sa 0), v tabuľke prostredí stĺpec „Volume size“ s percentom z kvóty, od 90 % žltý a od 100 % červený pruh s textom, že nové zväzky sú odmietnuté; v modáli kvóty pole „Volume size (GB)“ s nameranou hodnotou. V pravidlách alertov nový druh „Quota exceeded“ (percentá). V mocku má shop kvótu okolo 92 % nameranej veľkosti, takže je vidno varovanie.
- 2026-12-20: Redis insights: v detaile Redis databázy záložka „Insights“ s kartou Memory (použitá pamäť voči maxmemory s pruhom, politika, peak, RSS, fragmentácia, evikované kľúče; bez limitu odkaz do nastavení), Traffic (hit rate, operácie/s, klienti, expirované kľúče) a Persistence (AOF, posledný snapshot, zmeny od uloženia), tlačidlom „Reset statistics“, tabuľkou Key space s výberom databázy a tlačidlom „Scan“ (najväčšie kľúče s typom, TTL a pamäťou, poznámka že ide o vzorku), Slow log a Clients s „Kill“ pre admina (potvrdzovací modál). Vo formulári Redis sekcia „Memory limit“ s poliami maxmemory a maxmemory-policy (kontrola formátu a limitu voči pamäti, upozornenie na reštart). V mocku cache v shop production s plnou pamäťou, slow logom, troma klientmi a vzorkou kľúčov.
- 2026-12-20: vlastné metriky appky: vo formulári služby prepínač „Prometheus metrics“ (port, cesta, interval; worker musí zadať port). Na karte Metrics sekcia „Custom metrics“: počet scrapovaných inštancií a varovanie pri nescrapovaných, uložené grafy (mriežka ako História, úprava a odstránenie pre deployera), „Add chart“ s výberom metriky z mien appky, funkcie (rate/avg/sum/max/min/quantile), okna, služby, štítkov s hodnotami z Promethea, „A line per“, titulku a jednotky, s náhľadom; bez služby s metrikami návod. V Alerts nový druh „App metric“ (metrika, funkcia, okno, služba, štítky, alert na hodnotu štítka, „Fire below the threshold“). V mocku shop production web (web a worker) s troma grafmi a pravidlom shop-queue-backlog.
- 2026-12-20: prichádzajúce alerty: na stránke On-call sekcia „Inbound alerts“ so zoznamom endpointov (projekt / názov, odosielateľ Alertmanager/Grafana/Generic JSON, eskalačná politika, posledné volanie so stavom a chybou), tlačidlo „Payloads“ rozbalí 5 posledných prijatých tiel s počtami (firing/resolved, otvorené/aktualizované/vyriešené incidenty, zahodené), formulár na vytvorenie a úpravu (projekt, názov, odosielateľ, politika projektu) a modál s URL zobrazenou len raz a ukážkou konfigurácie pre daného odosielateľa; incidenty ukazujú zdroj, závažnosť a odkaz, politiky aj endpointy, ktoré ich používajú. V mocku endpoint shop/prometheus s dvoma payloadmi a ním otvorený potvrdený incident PostgresReplicationLag.
- 2026-12-20: história prihlásení: na stránke Account pod Sessions karta „Sign-in history“ (posledných 90 dní, najnovšie hore: ikona úspechu/zlyhania, prehliadač a systém, štítky „new device“, „failed“, „refused“, adresa, spôsob prihlásenia a dôvod zlyhania, čas; počet zlyhaných pokusov nad zoznamom, prvých 10 a „Show all“). Admin to isté vidí pri používateľovi v Users v rozbaľovacej sekcii „Sign-in history“. V mocku má peter nové zariadenie (iPhone), zlý kód 2FA a päť zlých hesiel zo skriptu.
- 2026-12-20: ďalšie šablóny: v galérii šablón pribudli Metabase, Gitea, listmonk, Outline a Directus (popis, parametre s pripnutou verziou obrazu a generovanými tajomstvami, po nasadení poznámka, kde sa prihlásiť a čo treba doplniť, napr. Outline potrebuje poskytovateľa prihlásenia). V mocku je v galérii všetkých jedenásť vstavaných šablón (mock-templates.json vygenerované zo šablón v Go).
- 2026-12-20: feedy stavových stránok: v nastaveniach stavovej stránky rozbaľovacia sekcia „Feeds and embedding“ so zoznamom adries na skopírovanie (Atom, RSS, JSON, iframe widget, Markdown odznak) a pole „Sites that may embed the widget“ (https originy, jeden na riadok); verejná stránka má v hlavičke `<link rel="alternate">` a pri nadpise Incidents ikonu feedu a odkaz RSS. V mocku má stránka shop povolený origin https://shop.example.com.
- 2026-12-20: osobné notifikácie: na stránke Account pod kontaktmi karta „Notifications“ so zoznamom odberov (projekt alebo „Every project“, kam poslať: môj email, všetky kontakty alebo konkrétny kontakt, zaškrtávacie udalosti Deploy failed/succeeded, Build failed, Alerts, čakajúce schválenia a žiadosti o prístup, „More events“ rozbalí ostatné, pri deployoch „Deploys only when I started them“), upozornenie keď „My email“ nikoho nedosiahne, a „Quiet hours“ (od, do, časová zóna; zadržané sa pošlú ako jedno zhrnutie, alerty počas služby prejdú). V zozname deployov aplikácie pribudlo „by <používateľ>“. V mocku má peter dva odbery (svoje deploye v shop emailom, alerty a schválenia všade na Slack) a tiché hodiny 22:00–07:00.
- 2026-12-21: súkromné stavové stránky: v nastaveniach stavovej stránky voľba „Who can see it“ (Public / Password / Project sign-in), pole pre heslo (prázdne ponechá staré), tímy a používatelia pre sign-in; pri súkromnej stránke odznak so zámkom v hlavičke a v zozname na Uptime, odkazy feedov s tokenom a tlačidlo Rotate token v „Feeds and embedding“, badge Markdown sa pre súkromnú stránku neponúka. V mocku stránka shop-partners s heslom.
- 2026-12-21: konfiguračné súbory: vo formulári aplikácie má každá služba sekciu „Config files“ (cesta v kontajneri, mód, zaškrtávacie „Secret“, textové pole s obsahom; uložený tajný súbor ukazuje v poli len hash a prázdne pole ho ponechá; kontrola cesty, kolízií s volumes a veľkosti 32/48 KiB). Na stránke aplikácie má služba pri volumes štítky súborov (zámok pri tajnom). V mocku má shop/production/web službu web s nginx konfiguráciou (odkaz ${{api.URL}}) a tajným /run/config/stripe.json.
- 2026-12-21: expirácia API tokenov: pri vytváraní tokenu výber „Expires in 7/30/90 days, 1 year“ (bez maximálnej životnosti aj „No expiry“), v zozname tokenov „used … ago“ / „not used yet“ a štítok „expires in N days“ (do 7 dní žltý) alebo „expired“; na stránke Users nová sekcia „API tokens“ s poľom „Maximum lifetime“ (dni, prázdne = bez maxima) a zoznamom „Unused tokens“ (filter 30/60/90/180 dní, používateľ, posledné použitie, Revoke s potvrdením). V mocku je maximum 90 dní, peter má token expirujúci o 5 dní a github-ci jeden nepoužívaný 95 dní a už expirovaný.
- 2026-12-21: typy health checkov: vo formulári aplikácie má každá služba prepínač „Custom health check“ (typ HTTP / TCP connect / gRPC health / Command, pre worker len Command; pri HTTP cesta, Host a hlavičky po riadkoch, pri gRPC názov služby, pri príkaze príkaz v kontajneri; Every, Timeout, „Restart after“ N zlyhaní a Grace), pri zapnutom sa skryje pole „Health check“ s cestou. Na stránke aplikácie štítok služby ukazuje cestu, príkaz alebo typ a „restart after N“. V mocku má shop/production/web worker príkazový check, shop/production/api HTTP check /ready s hlavičkou a plausible pri nasadení 2 vysvetlenie zlyhaného príkazového checku.
- 2026-12-21: údržba postgresu: na karte Insights pod štatistikami nová karta „Maintenance“: pruh veku transakčných ID voči wraparoundu (zelený/žltý/červený podľa 50/75 %), stav autovacuum, plán a ďalší beh, tabuľka tabuliek podľa mŕtvych riadkov (posledný vacuum/analyze s auto/manual, odhad bloatu označený „est.“, XID vek, štítok „no autovacuum“) s tlačidlami Vacuum a Analyze, indexy podľa odhadu bloatu (štítok „invalid“) s Reindex, tlačidlo „Vacuum database“, priebeh bežiaceho behu a zoznam behov s chybou; akcie pre admina s potvrdením. Vo formulári postgres databázy prepínač „Scheduled maintenance“ s cron poľom. V mocku má shop/production/main plán v nedeľu o 03:00, nafúknutú tabuľku events a neplatný index orders_created_at_idx_ccnew; spustený beh skončí po 8 s.
- 2026-12-21: MySQL a MariaDB insights: záložka Insights aj pre mysql/mariadb (komponent MySQLInsights) so štatistikami príkazov z performance_schema (Slowest / Most frequent / Most time, riadky odoslané a prečítané, chyby, Reset statistics), najväčšími tabuľkami s enginom, nepoužívanými a redundantnými indexmi (tlačidlo „Copy DROP“) a spojeniami z processlistu s „Kill query“ / „Kill connection“ pre admina; bez performance_schema nápoveda s odkazom do nastavení. Vo formulári databázy prepínač „Query insights“ aj pre mysql (predvolene zapnutý) a mariadb (predvolene vypnutý, stojí pamäť). V mocku má blog/production/db (mysql) štatistiky, sites/production/forum (mariadb) performance_schema vypnutú.
- 2026-12-21: MongoDB insights: záložka Insights aj pre mongodb (komponent MongoInsights) s kartami „Server“ (spojenia, operácie od štartu, pamäť) a „WiredTiger cache“ (pruh obsadenosti, dirty, read in / written out), „Slow operations“ z profilera (čas, dokumenty prečítané vs. vrátené, plán, COLLSCAN žltý, „Clear profiler“), „Collections“ so štatistikami veľkosti a rozbaľovacími indexmi (použitia, štítok „unused index“) a „Current operations“ s tlačidlom Kill pre admina (killOp s potvrdením); bez profilera nápoveda s odkazom do nastavení. Vo formulári mongodb databázy sekcia „Profiler“ s poľom „Slow operation threshold (ms)“ (prázdne = vypnutý). V mocku má analytics/production/docs profiler na 100 ms, tri kolekcie a dve bežiace operácie.
- 2026-12-21: časové osi incidentov a postmortemy: v bočnom menu nová položka „Incidents“ (pod On-call) so stránkou incidentov: tabuľka „Response times“ s MTTA a MTTR na projekt za 30/90 dní, zoznam všetkých incidentov s filtrami projekt / stav / obdobie, štítkom „postmortem draft/published“ a stránkovaním Newer/Older po 25. Detail incidentu (`#/incidents/<id>`, aj tlačidlo „Details“ na On-call) ukazuje časovú os s ikonami podľa druhu (otvorenie, stránkovanie s kanálom a výsledkom, eskalácia, aktualizácia, potvrdenie, vyriešenie, poznámky), pole „Add a note“ pre deployerov a kartu „Postmortem“ (Summary, Impact, Root cause v Markdowne bez HTML, action items s vlastníkom a zaškrtávaním, draft/published), ktorú admin projektu píše a cez „Publish to status page“ pošle ako text na nový alebo existujúci incident status page projektu. V mocku má shop otvorený, potvrdený aj vyriešený incident s publikovaným postmortemom a 32 starších incidentov.
- 2026-12-21: pozvánky používateľov: na stránke Users nová sekcia „Invites“ (rola, e-mail alebo „Invite <id>“, štítky 2FA/expired, projekty, roly v projektoch, tímy, kto a kedy, „N days left“, Revoke/Remove) a dialóg „Invite someone“ (rola, projekty, roly v projektoch, tímy, e-mail, „Expires in“ 1–30 dní, „Require two-factor sign-in“), ktorý po vytvorení raz ukáže odkaz s kopírovaním a či odišiel e-mailom. Verejná stránka #/invite/<token> (z /invite/<token>, bez prihlásenia) ukáže kto a s akou rolou pozýva, tlačidlá „Continue with <SSO>“, používateľské meno, heslo dvakrát, pri 2FA QR kód s kľúčom a kód, po prijatí recovery kódy a prihlási. V mocku čaká pozvánka pre jana@firma.sk (deployer v shop, 2FA) a jedna expirovaná; #/invite/demo otvorí prvú.
- 2026-12-21: rezervované mená databáz: formulár novej databázy hneď pri poli „Name“ hlási, keď je meno vlastnou databázou servera daného druhu (postgres: postgres, template0, template1; mysql/mariadb: mysql, sys; mongodb: admin, config, local; clickhouse: system, information-schema), a nedovolí uložiť; server to isté odmietne 422. Existujúce databázy s takým menom sa dajú ďalej upravovať. V mocku stačí v #/p/shop/production/newdb zvoliť mysql a meno mysql.
- 2026-12-21: hlavičky odpovedí na edge: vo formulári aplikácie pri webovej službe nová sekcia „Response headers“ s prepínačom „Security headers“ (HSTS max-age, Frame options, Referrer policy, includeSubDomains), zoznamom „Set“ (názov a hodnota, kontrola znakov, hop-by-hop a X-Flotila- odmietnuté) a poľom „Remove“ (napr. Server, X-Powered-By). Na stránke Edge majú trasy štítok „N headers · security“. V mocku má shop/production/web dve nastavené hlavičky (Cache-Control, Content-Security-Policy), odstránené Server a X-Powered-By a zapnutý bezpečnostný preset.
- 2026-12-21: prehliadač kľúčov redisu: na karte Insights redis databázy nová karta „Keys“ pod „Key space“: výber db, pole so vzorom (glob, napr. user:*) a Search, tabuľka kľúčov s typom, TTL a pamäťou, „Load more“ podľa kurzora SCAN a súhrn (počet kľúčov, ms, či je prejdený celý priestor); binárne názvy escapované so štítkom „binary“. Klik na kľúč otvorí dialóg s typom, veľkosťou/počtom položiek, TTL, pamäťou a náhľadom hodnoty (reťazec, zoznam s indexmi, hash pole/hodnota, sorted set so skóre, stream s ID a poľami; skrátené s „…“ a „The first N of M items“); admin projektu tam nastaví TTL v sekundách, Persist a Delete s potvrdením. V mocku má cache db 0 asi 90 kľúčov (sessions s TTL, user:*:profile, catalog:all, leaderboard, queue:emails, events stream, binárny img\xff\xd8), db 1 jeden hash.
- 2026-12-21: prehliadač schémy databázy: postgres, mysql a mariadb databázy majú novú kartu „Schema“ (deployer): vľavo „Tables“ s výberom schémy (postgres, „All schemas“ s počtami), vyhľadávaním podľa časti názvu, tabuľkou tabuliek a pohľadov s odhadom riadkov a veľkosťou, štítkom druhu (view, materialized view, partitioned table) a „Load more“ po 200; vpravo po kliknutí detail tabuľky: druh, engine, riadky, veľkosť, „Copy name“, stĺpce (typ, null, default, štítky PK/FK, identity/auto_increment, komentáre), „Indexes“ (metóda, stĺpce, unique/primary, podmienka čiastočného indexu, veľkosť, invalid), „Foreign keys“ a „Referenced by“ s odkazmi na druhú tabuľku, „Checks“ a pri pohľade „Definition“. V mocku má shop/production/main schémy public a billing (customers, orders, order_items, open_orders, invoices, monthly_revenue) a 260 tabuliek audit_NNN na stránkovanie; mysql a mariadb databázy to isté bez billing.
- 2026-12-21: import .env: v detaile appky (Settings → Environment variables) tlačidlo „Import .env“ a pri každej env skupine (aj v jej editore „Import .env…“) otvorí dialóg: vložiť text alebo vybrať súbor, „Preview“ ukáže kľúče s riadkom ako čipy +nový, ~zmenený, =nezmenený (porovnané so serverom, hodnoty nikdy), chyby podľa riadkov (vtedy sa nedá importovať), duplicitné kľúče a zaškrtávatko „Also remove“ pre kľúče, ktoré súbor nemá; „Import N changes“ pošle jeden PATCH `env_import`. V mocku parser v mock.js, appky majú vymyslené uložené hodnoty, takže existujúce kľúče vychádzajú ako zmenené, a skupiny porovnávajú so svojimi hodnotami.
- 2026-12-21: viac služieb na jednej doméne: vo formulári aplikácie pri webovej službe s doménou nové pole „Path“ (prefix ako /api, kontrola tvaru, /_flotila odmietnutá, chyba keď iná služba aplikácie má na tej istej doméne rovnakú cestu alebo tiež žiadnu, a keď je pri ceste zapnuté sign-in, spanie, SLO, presmerovania alebo autoscaling podľa požiadaviek) a prepínač „Strip the prefix“. Na stránke Edge trasy ukazujú cestu za doménou, štítok „strip“ a konflikt pre rovnakú doménu a cestu. V mocku má shop/staging/api cestu /api na staging.shop.example.com so stripom.
- 2026-12-21: retencia build obrazov: na karte Builds git appky pod zoznamom buildov nová karta „Images“: obrazy appky v build registry od najnovšieho s tagom, skráteným digestom, veľkosťou a vekom, stĺpec „Kept“ (newest N, štítok „in use“ s dôvodmi ako aktuálny obraz, deploy na rollback, running, preview; „shared“; „deleted at the next run“ žlto), „Show all“ nad 10, riadok s build cache (vždy ponechaná) a admin projektu maže obraz, ktorý sa nepoužíva, s potvrdením. Vo formulári appky pole „Build images to keep“ (source.keep_images). Na stránke Components pri Build registry tlačidlo „Image retention“: dialóg so zapnutím hodinového behu, počtom obrazov na appku, posledným behom (zmazané, uvoľnené bajty, chyby) a „Run now“. V mocku má každá git appka 26 obrazov po ~26 h, z toho 20 najnovších, aktuálny, jeden deploy na rollback a jeden obraz preview sú ponechané.
- 2026-12-21: RabbitMQ ako služba: vo formulári novej databázy nový druh „RabbitMQ“ (Message broker (AMQP), predvolene 4.4-management-alpine, 512 MB, meno je aj vhost) so zálohami; v detaile karta „Connection“ ukazuje AMQP URL, vhost a druhý riadok s management URL a pri „From your machine“ radu `-management` pre management UI na 127.0.0.1:15672; Backups popisuje, že sa zálohujú definície vhostu (fronty, exchange, bindingy, policy), nie správy. Nová karta „Insights“: „Broker“ (verzia, Erlang, uptime, správy ready/unacked, spojenia, kanály, konzumenti, fronty, exchange, rýchlosti publish/deliver/ack), „Memory and disk“ (pamäť voči high watermark s pruhom, voľný disk, alarmy) a tabuľka „Queues“ vhostu s filtrom podľa mena (ready, unacked, konzumenti, rýchlosti, pamäť; ready bez konzumenta zvýraznené). V mocku je shop/production/jobs s piatimi frontami (emails s 1240 správami bez konzumenta, orders.created, invoices, webhooks.retry, dočasná amq.gen-…).
- 2026-12-21: metriky control plane: na stránke Cluster pod „Health“ nová karta „Control plane“ s číslami repliky, ktorá odpovedala (meno repliky, verzia, od kedy beží, kedy ju naposledy scrapol Prometheus): requesty a 5xx za sekundu za poslednú minútu aj súčty od štartu, počet slučiek s chybami a leasov držaných touto replikou, heap, gorutiny a verzia schémy, pri read-only dôvod; „Busiest routes“ s 10 najčastejšími vzormi ciest (počet, 5xx, priemerná latencia) a rozbaľovacia tabuľka „Loops on this replica“ (posledný beh, trvanie, behy, chyby, lease „held here“/„another replica“). Pod kartou poznámka, že čísla sú len tejto repliky a celok je v Prometheus cez /metrics. V mocku 31 slučiek (notify a edge-dns s chybami, reconcile práve beží), polovica leasov držaná tu, šesť ciest.
- 2026-12-21: CORS na edge: vo formulári appky pri webovej službe pod „Response headers“ nová rozbaľovacia sekcia „CORS“ s prepínačom „Allow cross-origin requests“, povolenými originami (tagy, https://app.example.com, https://*.example.com alebo * samotná), metódami, request a exposed hlavičkami, „Preflight max age“ a zaškrtávadlom „Allow credentials“ (s * odmietnuté, rovnako Access-Control-*/Vary v Response headers); na stránke Edge pri route štítok „CORS <origin>“ alebo „CORS N origins“ so zoznamom v tooltipe. V mocku má shop/production/web dve originy (jedna s wildcardom), credentials a max age 3600.
- 2026-12-21: EXPLAIN v SQL konzole: na karte Console databázy (postgres, mysql, mariadb) vedľa „Run“ tlačidlá „Explain“ a „Explain analyze“ (len postgres a mariadb; tooltip hovorí, že analyze príkaz spustí a vráti späť, zápis len so „Allow writes“). Výsledok je strom plánu: typ uzla, tabuľka a index, odhadované riadky a cena, po analyze skutočné riadky, slučky a čas (riadky ďaleko od odhadu žlto), stĺpec „Share“ s pruhom, najdrahšie uzly červeno; klik na uzol rozbalí ostatné polia enginu, nad stromom žlté hinty (sekvenčný sken veľkej tabuľky, zlý odhad, filesort, dočasná tabuľka, sort na disk), „Raw JSON“ a „Copy JSON“. V mocku join orders a customers so sortom: pre postgres Sort → Hash Join → Seq Scan (horúci) a Index Scan, pre mysql/mariadb Query block → Sort → Nested loop; analyze zápisu bez „Allow writes“ vráti 403.
- 2026-12-21: globálne vyhľadávanie: command palette (Ctrl/⌘K, „/“ alebo „Search…“ v bočnom paneli) hľadá zadaný text na serveri (GET /api/search, s oneskorením 150 ms, kým nepríde odpoveď, stoja za ním appky, databázy a prostredia z načítaného stavu) a ukazuje skupiny Apps, Databases, Projects, Environments, Services, Domains, Status pages, Uptime checks a pre adminov Teams a Users v poradí podľa najlepšej zhody, so stavom pri appkách a databázach; pod nimi „Quick actions“ pre najlepšie appky (Logs, Shell, Redeploy s potvrdzovacím dialógom) a databázy (SQL console), potom „Go to“ stránky, „Create“ a „Actions“. Prázdne pole ukazuje „Recent“ (8 naposledy otvorených výsledkov z localStorage, „Clear recent items“) a stránky. V mocku hľadá mock.js nad vymyslenými projektmi, appkami, doménami, databázami, status stránkami, checkmi, používateľmi a tímami s rovnakým poradím ako server.
- 2026-12-21: TLS certifikáty uptime checkov: vo formulári checku pri https URL nové pole „Certificate warning (days)“ (predvolene 14, 0 vypne) a prepínač „Ignore certificate errors“; v detaile checku karta „TLS certificate“ s dátumom expirácie a počtom dní (farebne podľa stavu), vydavateľom, subjectom, menami ako čipy, problémom pri neplatnom certifikáte, SHA-256 fingerprintom a kedy bol videný, so štítkami „expiring“/„expired“/„invalid“; v zozname checkov a v komponentoch status page (admin) čip „cert N d“ alebo „cert invalid“; v Notifications nový alert `cert_expiring`. V mocku má api certifikát končiaci o 6 dní, storefront a payments platné.
- 2026-12-21: Valkey ako druh databázy: vo formulári novej databázy nový druh „Valkey“ (Cache and queues (Redis fork), predvolene 9.2-alpine) s rovnakou sekciou „Memory limit“ (maxmemory, maxmemory-policy) a rotáciou hesla ako Redis; v detaile databázy tie isté karty Insights (s verziou valkey), Keys, Console („Valkey console“), Dumps a proxy port 6379; apky ho linkujú ako REDIS_URL. V mocku databáza blog--production--sessions.
- 2026-12-21: viac schválení (pravidlo dvoch osôb): v nastaveniach projektu v karte Deploy approvals pri chránenom prostredí nový výber „Approvals“ (1-3); na stránke Approvals pri čakajúcej zmene s viac ako jedným potrebným schválením pruh „n of m approvals“ s menami tých, čo už schválili (čip s časom a komentárom v title) a „N more needed“; kto už schválil, má tlačidlo „Approved“ vypnuté, prvé schválenie toastom povie, koľko ešte chýba; v rozhodnutých „approved by alice, bob“ a pri zamietnutí „after 1 of 2 approvals (…)“; banner čakajúcej zmeny v detaile appky/databázy ukáže „1 of 2 approvals (jana)“. Udalosť `approval_partial` v skupine Approvals a v osobných notifikáciách. V mocku vyžaduje `shop/production` 2 schválenia, build čaká s jedným (jana), zmena workera bola schválená dvoma (jana, admin).
- 2026-12-21: vlastné TLS certifikáty: v nastaveniach projektu nová karta „Certificates“ (pod „Domains“) so zoznamom nahratých certifikátov (domény, vydavateľ, platnosť do s počtom dní a štítkom ok/expiring/expired, self-signed, typ kľúča, odtlačok SHA-256 s kopírovaním, „serves“ s doménami, ktoré edge práve obsluhuje, a poznámka, ak názov prebral iný certifikát) a tlačidlom „Upload certificate“: formulár s PEM reťazcom a kľúčom (vložiť alebo vybrať súbor) a voliteľnými doménami; Remove vráti doménu na ACME. Na stránke Edge v zozname certifikátov štítok „uploaded“ alebo „ACME“ a stav „pending“, kým edge nahratý certifikát ešte nepodáva. V mocku má shop dva certifikáty (shop.example.com od Acme Corp CA a wildcard *.internal.example.com, ktorému o 9 dní končí platnosť).
- 2026-12-21: kopírovanie súborov (flotila cp): v termináli appky/databázy v lište vedľa výberu inštancie tlačidlo „Files“ (nie pri interaktívnych behoch). Otvorí modál „Files in <inštancia>“ s dvoma časťami: „Download“ (cesta v kontajneri, tlačidlo Download stiahne súbor alebo adresár ako .tar; neexistujúca cesta = chyba) a „Upload“ (výber jedného či viacerých súborov, cieľový adresár, ktorý sa vytvorí, tlačidlo Upload; potom „Copied N files (…) into /dir“). Pod tým poznámka, že kópie sa nahrávajú s cestami a veľkosťami, a odkaz na `flotila cp`. V udalostiach typ file_copy v skupine Access; na Security v „Terminal sessions“ aj kópie súborov. V mocku stiahnutie vráti malý .tar s README.txt, cesta s „nope“ neexistuje a v zozname relácií je jedno stiahnutie /app/logs.
- 2026-12-21: pamäť nad rezerváciou (memory oversubscription): vo formulári appky pri službe pod „Memory“ prepínač „Burst above the reserved memory“ s poľom „Memory limit“ (aspoň rezervovaná pamäť, najviac 65536 MB; pri zapnutom limite hint pri Memory, že rezervácia je to, čo rátajú plánovanie, kvóty a náklady) a varovaním s príkazom `nomad operator scheduler set-config -memory-oversubscription=true`, keď je oversubscription v Nomade vypnutá (z GET /api/system); v súhrne služby aj na detaile appky pamäť ako „256–2048 MB“; v Right-sizing pri službe s limitom riadok „limit“ s návrhom z peaku a Apply nastaví aj memory_max_mb; v Policies nové pole „Max memory limit per instance“; na stránke Cluster v karte Nomad riadok „Scheduler binpack · memory oversubscription on/off“. V mocku majú workery v produkcii memory_max_mb 2048, `?nooversub` vypne oversubscription (varovanie vo formulári, 422 pri uložení, off na Cluster).
- 2026-12-21: watch paths pre monorepá: vo formulári git appky pod „Config file in the repository“ nové pole „Watch paths“ (textarea, jeden glob na riadok, `**` cez adresáre, `!` vylučuje; prázdne = každý push builduje); na detaile appky v karte Source riadok „Watch paths“ so vzormi. Na záložke Builds sa push, ktorý nezmenil nič pod vzormi, zobrazí ako build so stavom „Skipped“ (ikona preskočenia, „Skipped: no change under the watch paths“) a po otvorení namiesto logu dôvod a zmenené súbory. V mocku má appka api vzory services/api/**, libs/** a !**/*.md a v zozname buildov jeden preskočený push (docs/deploy.md, services/web/src/app.ts).
- 2026-12-21: build argumenty a build secrets: vo formulári git appky v sekcii zdroja pod „Build images to keep“ textové pole „Build arguments“ (NAME=value po riadkoch, kontrola mien) a „Build secrets“ (tagy s menami premenných appky, chyba ak meno nie je medzi premennými appky alebo je zároveň build argument; GIT_AUTH_TOKEN je rezervovaný). Hodnoty secrets sa nikde nezobrazujú, len mená. V mocku má appka api v projekte shop build argumenty NODE_VERSION a APP_VERSION a build secret SENTRY_DSN.
- 2026-12-21: DNS kontroly a JSON assertions: vo formulári uptime kontroly nový typ „DNS record“ s poľami Name, Record type (A, AAAA, CNAME, MX, TXT, NS), Resolver (voliteľný host:port), Expected values (jedna na riadok) a pri viacerých hodnotách „Passes when“ any/all; pri HTTP pod „Response contains“ sekcia „JSON assertions“ (cesta, equals/not equals/exists, hodnota; najviac 5, + Add assertion). Pri DNS kontrole alebo s assertions sa namiesto „Run from“ ukáže poznámka, že bežia len z control plane. Na detaile kontroly hlavička „A shop.example.com @1.1.1.1:53 · expects any of …“ a assertions ako štítky (status = "ok"); v zozname Uptime typ záznamu pred menom. V mocku je DNS kontrola shop--dns a API kontrola má dve JSON assertions.
- 2026-12-21: ďalšie notifikačné kanály: v „Add channel“ nové druhy Mattermost a Google Chat (URL webhooku len na zápis, https, s návodom, kde ho v aplikácii vytvoriť), Gotify (Server, https alebo http na privátnej adrese, a App token len na zápis; pod tým priority podľa udalosti) a Pushover (User or group key, App API token len na zápis, voliteľné Emergency retry/expire v sekundách s predvolenými 60/3600; text o núdzovej priorite pre výpadky uzlov, služieb a kontrol, zrušenej po vyriešení). V zozname kanálov vlastné farebné štítky; v osobných notifikáciách ich názvy. V mocku kanály ops-phone (Pushover) a homelab (Gotify na 10.0.0.20).
- 2026-12-21: postgres rozšírenia v databáze (pg_extensions): vo formulári postgres databázy pod „Extension“ nová sekcia „Extensions in the database“ so zaškrtávacími políčkami pre povolené contrib rozšírenia (pg_trgm, uuid-ossp, citext, hstore, unaccent, pgcrypto, … a rozšírenie z obrazu, ak je zvolené) s krátkym popisom; odškrtnuté rozšírenie dostane poznámku, že ostáva nainštalované. Na prehľade databázy karta „Extensions“ (pod „Users per app“) so zoznamom rozšírení zo zoznamu a nainštalovaných s verziou (a novšou verziou z obrazu), štítkami on the list / pending / not in the image / left installed / installed, pruhom „Waiting to create …“ s poslednou chybou a pre admina tlačidlom Drop (modál s DROP EXTENSION bez CASCADE); dole riadok s ďalšími dostupnými. V mocku má shop main pg_trgm, uuid-ossp, citext a ponechaný hstore (Drop ho odstráni), analytics events vector a pg_trgm.
- 2026-12-21: IP allowlisty tokenov a politika relácií: pri vytváraní tokenu (Account aj Tokens používateľa) v „Limit to projects, a lower role or addresses“ nové pole „Allowed addresses“ (IP adresy a CIDR rozsahy, najviac 20); v zozname tokenov „from 203.0.113.0/24 +1“ a tlačidlo „IPs“ s modálom na zmenu zoznamu (prázdny = odkiaľkoľvek). Pri CI trust pravidle v nastaveniach projektu voliteľné „Allowed addresses“ a v zozname „only from …“. Na stránke Users nová karta „Session policy“ (idle timeout v minútach 15-720, lifetime v hodinách 1-12); v zoznamoch relácií (Account, Users → Sessions) pri každej „ends in 25 min“ a nad nimi veta s politikou. V mocku má token „GitHub Actions: shop“ dva rozsahy a politika je 60 min nečinnosti.
- 2026-12-21: klonovanie appky: v detaile appky (pre deployera) tlačidlo „Clone“ vedľa „Save as template“. Modál „Clone <app>“ s výberom projektu (len tie, kde môže deployovať), prostredia (predvolene iné ako zdrojové) a mena, poľami „Domains“ pre každú webovú službu (prázdne = bez domén a bez edge nastavení domény), pri env „Copy the values and secret config files“ (len admin projektu; inak poznámka, že kľúče prídu prázdne) a „Suspend the N cron jobs“; potom výsledok: Created/Waiting for an approval, „Database links“ (→ cieľová databáza alebo „dropped: no database of that name“), kľúče na vyplnenie a „Not copied“ (backup, edge nastavenia, tajné súbory) s tlačidlom „Open the clone“. V mocku klon shop/production/web do staging (pod iným menom, web už existuje: 409) prelinkuje main, zahodí cache a ďalšie a vypíše zahodené edge nastavenia.
- 2026-12-21: sidecar a init úlohy: vo formulári appky pri službe nová časť „Sidecar and init tasks“ (tlačidlo „Task“, najviac 5): názov, image, lifecycle (sidecar / init / post stop), príkaz, CPU a pamäť, env ako KEY=value riadky a zaškrtávatko „Also the service's env“; na detaile appky pri službe štítky „sidecar otel“ / „init migrate“ s image a zdrojmi v title a v tabuľke inštancií stav každej úlohy (napr. „migrate · dead“, „otel · running“, failed na červeno); v záložkách Logs a Shell vedľa výberu inštancie výber úlohy (app alebo sidecar), Files v termináli kopíruje vo zvolenej úlohe. V mocku má shop/production/api init úlohu migrate a sidecar otel.
- 2026-12-21: pripnuté zálohy (pinned backups): na karte Backups databázy aj appky (volume backups) pri každom snapshote tlačidlo „Pin“ (modál s poznámkou, prečo sa drží), pri pripnutom čip „pinned“, pod časom poznámka s „pinned by X <kedy>“ a tlačidlá „Note“ (zmena poznámky) a „Unpin“ (len admin); v hlavičke zoznamu čip „n of m pinned“ (limit projektu) a tlačidlo „Pinned backup“, ktoré spustí zálohu a jej snapshoty pripne, keď dobehne (medzitým modrý pruh „A pinned backup started by … is running“, chyba ako žltý pruh); v druhom repozitári sa pripína snapshot kópie. V nastaveniach projektu nová karta „Pinned backups“ s počtom na databázu (1-100, predvolene 10). V mocku má shop--production--main jeden pripnutý snapshot spred migrácie (ana) a pripnutá záloha sa pripne po ~6 s.
- 2026-12-21: pre-renderovanie platformových jobov po upgrade: na stránke Components pod zoznamom komponentov nová karta „Platform jobs“ so štítkom Current / Pending / Needs attention, posledným behom (kedy, pre ktorú verziu, kto ho spustil), počtami „looked at · current · re-registered“ (bežiace a zlyhané žlto/červeno), zoznamom pre-registrovaných jobov (prvých 5, „Show all“) a chybami; tlačidlo „Re-render now“ ho spustí hneď. V mocku bolo pred 3 hodinami pre-registrovaných 5 z 14 jobov a Re-render now nájde všetky aktuálne.
- 2026-12-21: kópia prostredia bez domén: po skopírovaní prostredia výsledok pri každej appke vypíše žltým „Left out without a domain: service web: cors, …“ (nastavenia, ktoré potrebujú doménu) a poznámka pod zoznamom radí pridať domény a tie nastavenia znova. V mocku kópia shop/production vypíše pri web zahodené rate_limit, waf, cors, slo a ďalšie.
- 2026-12-21: používatelia databázy vytvorení ručne: karta „Users per app“ na prehľade databázy je teraz „Database users“ s časťami „Per app“ (doterajší zoznam) a „Made by hand“ (meno, rola ako čip, schéma, „rotates with the database“, kto a kedy vytvoril, kedy rotovaný); admin projektu má pri každom tlačidlá „Rotate“ (modál s novým heslom raz) a „Delete“ (potvrdzovací modál: zhodí ho aj s otvorenými sedeniami) a pod zoznamom formulár Name / Role / Schema (len postgres) / „Rotate with the database“ / Create, po ktorom modál ukáže používateľa, heslo a in-cluster URL iba raz. V mocku má postgres databáza ručného používateľa metabase (readonly, schéma reporting, ana).
- 2026-12-21: presmerovania a prepisy ciest na edge: vo formulári appky pri webovej službe nová časť „Redirects and rewrites“ (pod CORS) so zoznamom presmerovaní (from, to, kód 301/302/307/308, tlačidlo „Redirect“) a prepisov (from, to, tlačidlo „Rewrite“), s vysvetlením `*` a `{path}` a kontrolou v prehliadači (cesta služby, duplicity, najviac 100); na stránke Edge pri route čip „2 redirects · 1 rewrite“ s pravidlami v title. V mocku má shop/production/web presmerovanie /blog/* na blog a /sale (302) a prepis /v1/*.
- 2026-12-21: živé využitie (flotila top): na stránke projektu pod „Quota and usage“ nová karta „Live usage“: tabuľka služieb a databáz (prostredie/meno · služba alebo druh DB) so stavom, inštanciami bežiace/želané (žlto, keď chýbajú), CPU a pamäťou použitými teraz voči rezervácii s malým pruhom (žltý od 70 %, červený od 90 %, pri memory_max „max …“), reštartmi (žlto, keď nie sú 0) a výberom triedenia CPU/Memory/Restarts; obnovuje sa každých 10 s, bez metrík poznámka, kde ich zapnúť. V mocku má každá služba a databáza vymyslené využitie odvodené z mena a niektoré služby 4 reštarty.
- 2026-12-21: branch previews: v nastaveniach projektu na karte „Pull request previews“ nové pole „Branch previews“ (vzory vetiev po riadkoch, `*`/`**`/`!`) a „Branches at most“ (1-50, predvolene 5); v zozname prostredí pri `br-…` štítok „branch feature/checkout“ (namiesto „PR preview“), v „Running now“ za prostredím vetva v zátvorke a v záložkách prostredia ikona vetvy aj pre `br-` prostredia. Prostredia `br-` sa nikde neponúkajú ako cieľ (freezes, podpisy, náklady, compare). V mocku má shop vzory `feature/*` a `!feature/wip-*` a bežiace `br-feature-checkout` s appkou web.
- 2026-12-21: obnova jednotlivých tabuliek: v dialógu obnovy na karte Backups databázy (postgres, mysql, mariadb) zaškrtávatko „Only these tables“; po zaškrtnutí sa načíta zoznam tabuliek zo snapshotu (krátky job), filter a zaškrtávatká tabuliek s počtom vybraných, voľba „Next to the live tables“ (ako <tabuľka>_restored_<čas>) alebo „Under their own names“ s „Replace the rows of existing tables“ (najprv sa zálohujú), varovanie podľa voľby a tlačidlo „Restore N tables“; pri poslednej obnove čip s tabuľkami, v zozname snapshotov čip „pre-restore“ pri zálohe pred nahradením (bez Pin). V mocku 9 tabuliek pre postgres, 7 pre mysql a log s počtami riadkov.
- 2026-12-21: viackrokové HTTP kontroly (http-steps): vo formulári uptime kontroly nový typ „Multi-step HTTP“ s editorom krokov (najviac 10): meno, metóda, URL, hlavičky (zaškrtávatko „secret“, Authorization a Cookie vždy; uložené tajné hodnoty ako „stored · leave empty to keep“), telo pri POST/PUT/… s „secret“, očakávaný status, text v odpovedi, JSON podmienky a „Captures“ (JSON cesta alebo hlavička → `{{name}}`, pod URL ďalších krokov „Usable here“), poradie šípkami; timeout do 60 s pre všetky kroky, len z control plane. Detail kontroly má kartu „Steps“ s krokmi, tajné hlavičky ako „(secret)“, zachytené premenné ako čipy a padajúci krok zvýraznený na červeno; zoznam ukazuje „3 steps · <URL>“. V mocku shop--checkout (prihlásenie, účet, košík).
- 2026-12-21: plánovaná údržba nodov: na stránke Cluster pri každom node tlačidlo „Maintenance“ (modál so začiatkom „Now“ alebo dátum a čas, trvaním 30 min až 3 dni, dôvodom a termínom drainu; keď v poole nie je iný voľný node, žlté upozornenie a zaškrtávatko „Drain it anyway“, bez neho sa nedá uložiť), v stĺpci Status riadok „maintenance until …“ / „maintenance <kedy>“; nová karta „Maintenance“ s aktívnymi a plánovanými oknami (node, okno so začiatkom a koncom, trvanie a deadline, stav active/scheduled, čakanie na upgrade alebo chyba, dôvod a kto) a tlačidlami „End now“ / „Cancel“, minulé okná cez „Show past windows“; v Events nová skupina „Cluster“ s typom node_maintenance. V mocku je workers-a3f9c1 v údržbe, fsn1-2 má plánovanú výmenu disku o 30 h a fsn1-3 ukončenú údržbu.
- 2026-12-21: ďalšie šablóny 2: v galérii šablón pribudli Grafana, Vaultwarden (parameter „Sign-ups allowed“), Nextcloud (postgres + redis, limit nahrávania), Mattermost, PocketBase a Forgejo s pripnutými verziami obrazov a poznámkami po nasadení; monogramy vstavaných šablón majú farbu podľa značky (Grafana oranžová, Nextcloud modrá, Gitea zelená…), ostatné ako doteraz podľa hashu mena. V mocku je v galérii všetkých sedemnásť vstavaných šablón (mock-templates.json vygenerované zo šablón v Go).
- 2026-12-21: uložené vyhľadávania logov: na stránke Logs pod filtrami nová rozbaľovacia karta „Saved searches“ s počtom a tlačidlom „Save current filters“ (modál s menom a zaškrtávatkom „Share with project …“, povoleným len pre deployera vybraného projektu); riadky s menom (klik otvorí filtre a hľadá), štítkom „shared · projekt“ alebo „yours“, zhrnutím filtrov alebo dôvodom, prečo sa nedá spustiť, tlačidlom „Alert“ pre adminov (modál s menom pravidla, počtom riadkov a oknom → log_match pravidlo) a × na odstránenie. V mocku zdieľané „Checkout errors“ projektu shop a vlastné „Timeouts anywhere“ a „Platform warnings“.
- 2026-12-21: politika dvojfaktorového prihlásenia: na stránke Users pod „Session policy“ nová karta „Two-factor policy“ (zaškrtávatko „Require two-factor sign-in“, výber „Who“ Everyone / Deployers and admins / Admins, „Grace period“ v dňoch, „Exempt single sign-on accounts“, „In force since …“) a zoznam „Out of policy“ s čipmi „grace until …“ (žltý) alebo „limited to setting up 2FA“ (červený); v zozname používateľov čip „2FA due <dátum>“ alebo „2FA required“. Počas lehoty žltý pruh nad obsahom „Set up two-factor sign-in by …“ s odkazom na Account; po lehote namiesto celej aplikácie stránka „Set up two-factor sign-in“ s nastavením autentifikátora a passkey a tlačidlom „I have set it up, continue“ (polling a systém sa vtedy nenačítavajú, 403 `2fa_required` znovu načíta /api/me). V mocku politika pre deployerov a adminov so 14-dňovou lehotou a používateľka jana v lehote.
