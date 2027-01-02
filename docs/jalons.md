# Jarvis — historique des jalons

Historique des jalons et tickets, déplacé de `CLAUDE.md` (ticket Audit 18,
QUA-06). Lu par la page Admin › Architecture. Il garde l'histoire, y compris
des décisions remplacées depuis : **en cas de contradiction, `CLAUDE.md`
(« Décisions et règles en vigueur ») fait foi.** Pour retrouver le pourquoi
d'une décision, cherche (grep) plutôt que de tout lire.

## État des jalons
- **Jalon 1 — squelette CLI + étage Triage : fait.**
  - `internal/triage` : `TextExtractor` (port) avec `FakeExtractor` (tests
    unitaires, aucune dépendance externe) et `PdftotextExtractor` (impl
    réelle, testée séparément sous le tag `integration`, nécessite
    `pdftotext`/poppler-utils sur le PATH).
  - Score de triage explicite et configurable (`Thresholds` : caractères
    min/page, ratio imprimable, ratio de lettres, seuil document) — voir
    `internal/triage/score.go`.
  - CLI : `jarvis triage <fichier.pdf>` → JSON sur stdout
    (`has_text_layer`, `score`, `reasons`, détail par page).
  - Fixtures dans `testdata/fixtures/` (native/scanné/mixte), générées de
    façon déterministe par `scripts/gen_fixtures.py`.
  - `make test` (unitaire, aucun binaire externe requis) et
    `make test-integration` (nécessite `pdftotext`) passent tous les deux.
- **Jalon 2 — ports modèles + étage Parsing (fake VLM) : fait.**
  - `internal/vlm` : port `Client` (`ParsePage(ctx, PageImage) (ParseResult, error)`)
    avec `FakeClient` (résultats préconfigurés par page, enregistre les
    appels reçus pour les assertions de test). `ParseResult` porte déjà
    `Model` (nom+version) et `Prompt`, pour la reproductibilité — même en
    fake, le contrat est là. Implémentation HTTP réelle (llama.cpp) :
    jalon 3.
  - `internal/parsing` : port `Renderer` (rendu PNG d'une page) avec
    `FakeRenderer` (tests unitaires) et `PdftoppmRenderer` (impl réelle via
    `pdftoppm -singlefile`, testée sous tag `integration`).
    `PagesNeedingParsing(triage.Result) []int` relie triage → parsing
    (pages non "usable"). `Parser.ParsePages` orchestre rendu + VLM par
    page : un échec (rendu ou VLM) marque la page `Failed` avec son
    `Error` et n'interrompt pas les autres pages (conforme à la stratégie
    d'échec retenue) ; seule une erreur de niveau document (contexte
    annulé) interrompt le traitement.
  - DPI par défaut : 200 (imposé par le brief), configurable via
    `Parser.DPI`.
  - Pas de câblage CLI pour cette étage : sans serveur VLM réel branché,
    une commande `jarvis parse` n'aurait rien de significatif à faire.
    Elle arrivera au jalon 3 avec l'implémentation HTTP.
- **Jalon 3 — implémentation HTTP réelle du port VLM + câblage CLI : fait
  côté code.** Reste le test end-to-end contre un vrai serveur (voir
  ci-dessous).
  - `internal/vlm.HTTPClient` : implémente `Client` contre une API chat
    completions compatible OpenAI (le standard exposé par `llama.cpp
    server`). Testé via `httptest`, aucun modèle/GPU requis.
  - CLI : `jarvis parse --vlm-url URL --vlm-model NAME
    [--vlm-model-version V] [--dpi N] [--vlm-timeout D] <fichier.pdf>` —
    enchaîne triage puis, pour les pages sans texte fiable, rendu + VLM.
    `--vlm-url`/`--vlm-model` sans défaut silencieux (délibéré, pour la
    provenance).
  - **Modèle VLM choisi (argumenté, cf. échange avec l'utilisateur) :
    olmOCR-2-7B-1025 (AllenAI, fine-tune Qwen2.5-VL-7B), licence Apache
    2.0, quantization GGUF Q6_K (~6.25 Go), servi via `llama.cpp server`.**
    olmOCR-Bench ≈ 82.4, OmniDocBench ≈ 82.3 — meilleur score des 3
    candidats évalués (vs Nanonets-OCR-s 60.7 sur OmniDocBench, Qwen2.5-VL-3B
    sans score direct sur ces deux benchmarks). RAM machine : 24 Go,
    largement suffisant pour cette quantization.
  - **Test end-to-end réel : fait et validé**, contre un vrai
    `llama.cpp server` servant olmOCR-2-7B-1025 (Q6_K). Voir "Setup local
    du VLM" ci-dessous pour reproduire.
    - `native.pdf` (texte natif) : triage détecte `has_text_layer: true`,
      0 page envoyée au VLM — comportement attendu, coûteux en inférence
      évité.
    - `scanned_content.pdf` (nouvelle fixture, cf. corpus) : triage
      détecte `has_text_layer: false`, la page est rendue puis envoyée au
      VLM réel, qui retourne une transcription exacte du contenu source
      (`"Facture n. 2026-0042\nFournisseur: Acme SARL\nTotal: 123.45
      EUR"`), avec `model`/`model_version`/`prompt` correctement
      journalisés dans la sortie CLI.
    - Point notable : `scanned.pdf` (page vide, utilisée pour les tests
      de triage) fait dégénérer le VLM en génération répétitive sans
      jamais atteindre de token de fin — une page blanche n'a rien à
      décrire, ce n'est pas un bug du client HTTP. D'où l'ajout de
      `scanned_content.pdf` (image réaliste, point d'arrêt naturel) pour
      exercer le VLM correctement. Non bloquant pour la suite (les vrais
      documents ont du contenu), mais à garder en tête si jamais une page
      quasi-vide se présente en production : prévoir un timeout et
      accepter l'échec (cohérent avec la stratégie retenue).

### Corpus de fixtures (testdata/fixtures/, régénéré par scripts/gen_fixtures.py)
- `native.pdf` — texte natif, 1 page.
- `scanned.pdf` — 1 page vide, aucun texte ni image (triage uniquement).
- `mixed.pdf` — 2 pages, texte natif + page vide.
- `scanned_content.pdf` — 1 page, image JPEG (rendu de native.pdf) sans
  texte natif ; simule une vraie page scannée avec du contenu à
  transcrire. Dépend de `pdftoppm` + `sips` (macOS) au moment de la
  génération uniquement — le fichier généré, lui, est indépendant de tout
  outil.

### Setup local complet (llama.cpp + olmOCR-2-7B-1025 + Qwen3-8B)
```
brew install llama.cpp   # fournit `llama-server`

# --- VLM (étage Parsing) ---
mkdir -p ~/models/olmocr2
BASE="https://huggingface.co/lmstudio-community/olmOCR-2-7B-1025-GGUF/resolve/main"
curl -L -o ~/models/olmocr2/olmOCR-2-7B-1025-Q6_K.gguf "$BASE/olmOCR-2-7B-1025-Q6_K.gguf"
curl -L -o ~/models/olmocr2/mmproj-olmOCR-2-7B-1025-F16.gguf "$BASE/mmproj-olmOCR-2-7B-1025-F16.gguf"

llama-server \
  -m ~/models/olmocr2/olmOCR-2-7B-1025-Q6_K.gguf \
  --mmproj ~/models/olmocr2/mmproj-olmOCR-2-7B-1025-F16.gguf \
  --host 127.0.0.1 --port 8080 \
  --ctx-size 8192 \
  --image-min-tokens 1024   # recommandé par llama.cpp pour les Qwen-VL (précision du grounding)

# --- LLM (étage Extraction), dans un second terminal, port différent ---
mkdir -p ~/models/qwen3-8b
curl -L -o ~/models/qwen3-8b/Qwen3-8B-Q5_K_M.gguf \
  "https://huggingface.co/unsloth/Qwen3-8B-GGUF/resolve/main/Qwen3-8B-Q5_K_M.gguf"

llama-server \
  -m ~/models/qwen3-8b/Qwen3-8B-Q5_K_M.gguf \
  --host 127.0.0.1 --port 8081 \
  --ctx-size 8192

# --- Pipeline complet, dans un troisième terminal ---
jarvis process \
  --vlm-url http://127.0.0.1:8080/v1 --vlm-model olmOCR-2-7B-1025 --vlm-model-version Q6_K \
  --llm-url http://127.0.0.1:8081/v1 --llm-model qwen3-8b --llm-model-version Q5_K_M \
  --doc-type facture \
  fichier.pdf

# Étages isolés, toujours disponibles si besoin :
jarvis triage fichier.pdf
jarvis parse --vlm-url http://127.0.0.1:8080/v1 --vlm-model olmOCR-2-7B-1025 fichier.pdf
```
Les poids (~13 Go au total pour les deux modèles) sont dans `~/models/`,
**hors du dépôt** (trop volumineux, non versionnables proprement).

Performances observées sur le MacBook Air M3 (24 Go), les deux serveurs
tournant simultanément :
- VLM (olmOCR-2-7B, Q6_K) : ~91 tokens/s en lecture de prompt, ~14.6
  tokens/s en génération.
- LLM (Qwen3-8B, Q5_K_M) : extraction JSON contrainte en quelques
  secondes une fois le modèle chargé (le premier appel inclut le
  chargement à froid, ~20-30s).
- Pipeline complet sur une page scannée (triage → VLM → LLM) : ~80s de
  bout en bout.

### Application web unifiée (cmd/jarvisapp)
**Un seul binaire, un seul port** — remplace depuis le jalon 13 les deux
anciens binaires `cmd/jarvisweb` (upload/suivi) et `cmd/codebrowser`
(navigateur de code/tests), fusionnés sous une nav commune (Importer ·
Documents · Tickets · Classes · Modèle · Tests · Architecture — renommée au jalon 22,
Modèle ajouté au jalon 24, Tickets au jalon 26, Architecture au jalon 29 ; depuis
le jalon 33, deux espaces : l'application — Importer, Documents, Emails (jalon 39), Notes, Tâches,
Projets (ticket « Projets »), Tickets — et l'Admin sous /admin — Agents, Activité (ticket « Améliorer l'ergonomie »), Architecture, Supervision (ticket « Page admin »), Classes, Modèle, Tests). Voir "État des jalons" plus bas pour le détail de la
fusion, et "Atelier de code" pour le détail du navigateur de code/tests
lui-même (moteurs inchangés par la fusion). Une page **Raccourcis**
(`/shortcuts`) explique la fenêtre Ctrl+K / ⌘K et le favori « Envoyer à
Jarvis » ; elle est liée depuis l'Assistant et la fenêtre Ctrl+K.

**Usage quotidien recommandé : le lanceur** (`cmd/jarvis-launcher`,
jalon 14) démarre VLM + LLM + `jarvisapp` en un geste et ouvre le
navigateur — voir "État des jalons" pour le détail. `make package-app`
produit `dist/Jarvis.app`, à glisser dans le Dock. Ce qui suit est la
séquence manuelle, utile pour déboguer étape par étape.
```
# Une fois (regénère les templates après toute modif de .templ) :
go install github.com/a-h/templ/cmd/templ@latest   # ajoute $(go env GOPATH)/bin au PATH
make build-app

# Les deux serveurs llama.cpp du setup ci-dessus doivent tourner
# (VLM :8080, LLM :8081), puis (MONGO_URI = connexion Atlas, cf. jalon 12) :
./bin/jarvisapp \
  --vlm-url http://127.0.0.1:8080/v1 --vlm-model olmOCR-2-7B-1025 --vlm-model-version Q6_K \
  --llm-url http://127.0.0.1:8081/v1 --llm-model qwen3-8b --llm-model-version Q5_K_M \
  --mongo-uri "$MONGO_URI" \
  --out-dir ./data/results \
  --addr 127.0.0.1:8090

# Puis ouvrir http://127.0.0.1:8090 — Upload (upload d'un PDF, résultat
# affiché dès qu'il est prêt, poll HTMX automatique), Classes/Tests
# (navigateur de code, cf. "Atelier de code" plus bas).
```
Flags du multi-environnement (jalons 42-51) : `--auth-config`
(`~/.jarvis/oauth.json` par défaut — **absent, l'authentification est
désactivée** et l'application se comporte comme avant, un seul
environnement et aucun écran de connexion), `--accounts-prefix`
(collections des comptes), `--changes-collection` (journal des
modifications, onglet Activité), `--changeset-collection` (modifications
en attente de commit, onglet Changements ; vide = écritures directes),
`--watch-env` (environnement auquel appartiennent les fichiers déposés
dans `--watch-dir`), `--public-url` (adresse HTTPS d'un proxy TLS local —
Tailscale Serve — par laquelle l'application est aussi atteinte, depuis
l'iPhone ; vide = désactivé, exige l'authentification ; `public_url` dans
`launcher.json`). La clé qui chiffre les identifiants de services tiers
est `~/.jarvis/secret.key` (créée au premier démarrage, 0600) — la perdre
rend le mot de passe de la boîte mail illisible, il faudra le ressaisir.

Flags utiles : `--mongo-uri` (**requis**, jalon 12 — les jobs, PDF source
compris, sont persistés dans MongoDB), `--mongo-db`/`--mongo-collection`
(défauts `jarvis`/`jobs`), `--work-dir` (fichiers temporaires de
traitement, vide = répertoire temporaire système), `--out-dir` (copie
locale additionnelle facultative des résultats, comme pour `jarvis
process` — MongoDB reste la source de vérité), `--dpi`/`--vlm-timeout`/
`--llm-timeout` (mêmes défauts que la CLI), `--module-dir` (racine du
module pour le navigateur de code, vide = répertoire courant),
`--watch-dir`/`--watch-interval` (ingestion automatique de PDF déposés
dans un dossier, jalon 16 ; vide = désactivée ; récursive depuis le
jalon 56, `--watch-max-backlog` borne les documents en attente),
`--folders-collection` (dossiers de la bibliothèque, jalon 56), `--concurrency` (pages
traitées en parallèle par document, VLM et extraction — défaut 4, aligné
sur les slots par défaut de `llama-server` ; 1 = séquentiel, jalon 21),
`--index-concurrency` (imports « stocker et indexer » simultanés, sans
modèle, 1 ou 2 — ticket « Import en masse »), `--calendar-config`
(`~/.jarvis/calendar.json` par défaut : agendas ICS, adresses chiffrées ;
vide = aucun agenda téléchargé), `--calendar-interval` (15 min — ticket
« Agenda »), `--notifications` (défaut vrai ; false = aucune notification),
`--notifications-collection` et `--notification-settings-collection`
(défauts `notifications`/`notification_settings` — ticket « Notifications »),
`--audit-tickets` (défaut vrai ; false = aucun ticket d'audit créé),
`--audit-doc` (`docs/audit-securite-qualite.md` — ticket « Sécurité et
qualité »), `--security-audit` (défaut vrai), `--security-audit-interval`
(1 h), `--security-audit-max-age` (24 h), `--security-audit-max-tickets`
(3) et `--security-audit-state` (`~/.jarvis/security-audit.json` — ticket
« Agent sécurité ») et `--allowed-hosts` (noms d'hôte acceptés en plus ; tout autre
en-tête `Host` reçoit 421 — ticket « Audit 01 »).
`make run-app` lance tout avec les valeurs par défaut du setup ci-dessus
(`MONGO_URI` doit être exporté dans l'environnement).

**Hébergement plus tard :** le binaire est un serveur `net/http`
standard. Pour un déploiement distant, pointer `--vlm-url`/`--llm-url`
vers les serveurs `llama.cpp` alors accessibles et exposer `--addr`
derrière un reverse proxy (TLS, auth) — rien dans le code n'est
spécifique à `localhost`.
- **Jalon 4 — registre de types + dérivation JSON Schema + étage
  Extraction (fake LLM) : fait.**
  - `internal/schema` : `Field[T]{Value, Confidence, SourceSnippet}`
    (générique) porte la provenance de chaque valeur extraite —
    confiance + extrait source, comme exigé. `Derive(reflect.Type)
    (map[string]any, error)` dérive un JSON Schema par réflexion pure
    (aucune dépendance externe) : reconnaît `Field[T]` structurellement,
    gère struct/slice/pointeur(optionnel)/tags `json`+`desc`.
  - Bbox : voir jalon 7 ci-dessous — pas fait à ce stade-ci de l'historique
    (implémenté ensuite, jalons 1-6 sont restés dans l'ordre où ils ont
    été livrés).
  - `internal/doctype` : `Registry` (générique, `Register[T]`), jeu de
    types **ouvert** (pas figé) — `Facture` enregistrée comme premier
    exemple ; ajouter "pièce d'identité", "correspondance", etc. ne
    touche ni `internal/schema` ni `internal/extraction`.
  - `internal/llm` : port `Client.Extract(ctx, ExtractRequest)
    (ExtractResult, error)` avec `FakeClient` (même forme que
    `internal/vlm.FakeClient`). Implémentation HTTP réelle (décodage
    contraint par JSON Schema via llama.cpp) : jalon 5.
  - `internal/extraction` : `LowConfidenceFields(json, seuil)` (fonction
    pure, marche récursive sur le JSON décodé, chemins du type
    `adresse.ville` / `lignes[1]`) + `Extractor.ExtractPages` (même
    forme que `parsing.Parser.ParsePages` : échec par page = marquage
    immédiat + continue, seule une annulation de contexte interrompt).
    Confiance basse = `NeedsReview`, **pas** un échec — distinct de
    `Failed` (erreur LLM ou JSON non conforme au schéma). Seuil par
    défaut 0.7 (`DefaultConfidenceThreshold`).
  - Pas de câblage CLI : comme pour le parsing au jalon 2, une commande
    `jarvis extract` sans vrai LLM branché n'aurait rien de significatif
    à faire. Arrivera au jalon 5.
- **Jalon 5 — implémentation HTTP réelle du port LLM + pipeline complet +
  câblage CLI : fait, validé end-to-end.**
  - `internal/llm.HTTPClient` : implémente `Client` contre l'API chat
    completions compatible OpenAI, avec `response_format: {"type":
    "json_schema", "json_schema": {...}}` (décodage contraint par le
    schéma dérivé de `internal/schema`) — extension supportée par
    llama.cpp server, confirmée empiriquement avant implémentation.
    Testé via `httptest`, aucun modèle/GPU requis.
  - **`internal/pipeline` (nouveau)** : comble un manque identifié au
    jalon 2 (le triage ne conservait que des stats, pas le texte).
    `Merge()` (fonction pure) combine le texte natif des pages "usable"
    et le Markdown VLM des autres pages en une liste unique triée par
    page ; une page non-usable dont le parsing VLM a échoué est exclue
    (pas de fallback silencieux). `Pipeline.Run()` enchaîne
    Triage → Parsing → Extraction en réutilisant tel quel chaque étage
    existant (aucun étage n'a eu besoin d'être modifié).
  - CLI : `jarvis process --vlm-url URL --vlm-model NAME --llm-url URL
    --llm-model NAME --doc-type NAME <fichier.pdf>` — pipeline complet,
    JSON sur stdout. Toujours pas de défaut silencieux sur les
    URLs/noms de modèle/doc-type.
  - **Modèle LLM d'extraction choisi (argumenté) : Qwen3-8B (Apache 2.0,
    GGUF Q5_K_M, ~5.85 Go), servi par une seconde instance
    `llama.cpp server` (port distinct du VLM).** Comparé à
    Qwen2.5-7B-Instruct (même famille que le VLM mais légèrement en
    retrait sur IFEval face à Llama3.1-8B) et Hermes-2-Pro-Mistral-7B
    (spécifiquement tuné JSON/function-calling, 81% JSON eval, mais base
    Mistral-7B-v0.1 plus datée, contexte 8192). Argument retenu : le
    décodage étant de toute façon contraint par notre JSON Schema (la
    validité JSON est garantie structurellement, pas besoin qu'un modèle
    soit "bon en JSON mode"), la qualité de raisonnement pour extraire
    les bonnes valeurs prime — d'où Qwen3-8B, génération la plus récente
    des trois.
  - **Test end-to-end réel : fait.** Les deux serveurs (`llama-server`
    VLM sur :8080, `llama-server` LLM sur :8081) tournent simultanément —
    ~13 Go de poids cumulés, confortable sur les 24 Go de la machine.
    - `native.pdf` : triage détecte le texte natif, `parsing: []` (VLM
      jamais appelé), extraction retourne les 3 champs de `Facture` avec
      confiance 1.0 et `source_snippet` exact, `needs_review: false`.
      ~59s (dominé par le chargement à froid du modèle LLM au premier
      appel).
    - `scanned_content.pdf` : triage détecte l'absence de texte, VLM
      transcrit fidèlement la page, extraction retourne les mêmes 3
      champs corrects à partir du Markdown VLM (pas du texte source
      original — validation que la chaîne complète fonctionne, pas
      seulement chaque étage isolément). ~82s.
  - Serveurs arrêtés proprement après le test (aucun processus résiduel).
- **Jalon 6 — stockage définitif : fait.**
  - `internal/store` :
    - `HashFile(path)` — SHA-256 du document source (provenance).
    - `BuildRecords(hash, path, docType, processedAt, pipeline.Result)`
      (fonction pure) assemble un `DocumentRecord` (résumé) et un
      `[]PageRecord` (un par page) à partir du résultat du pipeline —
      chaque `PageRecord` porte sa source (native/vlm), le modèle et le
      prompt de chaque étage traversé, le JSON extrait, et
      `needs_review`/`failed`.
    - `WriteRecords(dir, doc, pages)` écrit
      `dir/<hash>/document.json` + `dir/<hash>/page-<N>.json` (JSON
      indenté, lisible). Un rejeu du même document écrase ces fichiers —
      c'est l'état courant, pas l'historique.
    - `AppendRunLog(dir, hash, entry)` — **log de rejeu append-only**,
      `dir/<hash>/runs.jsonl` : une ligne par exécution
      (timestamp, pages totales/en revue/en échec), jamais écrasée,
      pour garder trace des tentatives successives sur un même document
      (utile si on rejoue avec un autre modèle/prompt).
  - CLI : `jarvis process ... --out-dir DIR` (optionnel, vide par défaut
    = comportement inchangé, stdout uniquement). Persistance faite
    seulement après un `pipeline.Run` réussi — un échec de niveau
    document n'a pas de résultat cohérent à écrire.
  - Testé : unitaire (fonctions pures + écriture disque via `t.TempDir()`)
    et intégration CLI (deux serveurs `httptest` en mémoire simulant VLM/
    LLM, aucun vrai modèle requis) + démo manuelle inspectée à l'œil.
  - Pas d'index cross-documents (ex. SQLite) : hors scope de ce jalon,
    et de toute façon prévu côté Atlas phase 2 si besoin (cf. plus bas).
- **Jalon 7 — bbox pour les pages à texte natif : fait (portée
  partielle, assumée).**
  - `internal/bbox` : port `Extractor.ExtractWords` avec `FakeExtractor`
    (tests) et `PdftotextBBoxExtractor` (réel, via `pdftotext -bbox` —
    XML poppler, mots positionnés en points PDF, indépendant du DPI de
    rendu). `FindSnippetBBox(words, snippet)` (fonction pure) localise le
    rectangle englobant d'un `source_snippet` : correspondance exacte
    d'une séquence contiguë de mots normalisés en priorité, repli sur
    l'enveloppe des tokens trouvés individuellement si la séquence exacte
    échoue, `ok=false` si rien n'est trouvé (jamais de bbox inventé).
  - `internal/extraction.AttachBBoxes(json, words)` enrichit le JSON déjà
    produit par le LLM (ajoute `"bbox"` à chaque champ `schema.Field` dont
    le snippet a été localisé) — n'est **pas** dans le JSON Schema envoyé
    au LLM : le LLM ne connaît pas les coordonnées, seul le texte qu'il a
    recopié permet de les retrouver après coup.
  - `pipeline.Pipeline.BBox` (optionnel, `nil` = désactivé) : enrichit
    uniquement les pages `SourceNative` (texte natif). Toute erreur
    (extracteur indisponible, snippet introuvable) dégrade
    silencieusement vers "pas de bbox" plutôt que de faire échouer le
    pipeline — cohérent avec le principe "bonus de provenance, jamais
    bloquant".
  - CLI : câblé par défaut dans `jarvis process` (`PdftotextBBoxExtractor{}`).
  - **Portée assumée, pas cachée : les pages passées par le VLM (scannées)
    n'ont toujours pas de bbox.** Un mot positionné suppose une couche
    texte native ; une page scannée n'en a pas par définition. Deux pistes
    pour combler ce trou plus tard, ni l'une ni l'autre entreprise ici :
    (a) une passe OCR dédiée (ex. Tesseract) sur le PNG déjà rendu pour
    l'étage Parsing, uniquement pour obtenir des coordonnées de mots (le
    VLM resterait la source du texte/Markdown) ; (b) un VLM "grounding"
    capable de renvoyer des coordonnées dans sa sortie (peu fiable pour
    la plupart des modèles document actuels, olmOCR-2 inclus). Décision à
    prendre si le besoin se présente sur un vrai document scanné.
  - Testé : unitaire (matching pur, fakes) et intégration (vrai
    `pdftotext -bbox` sur les fixtures, y compris le cas page vide) +
    bout en bout réel confirmé sur `native.pdf` via le test CLI existant
    (`cmd/jarvis/process_store_integration_test.go`, avec un LLM stubé
    mais un vrai `pdftotext`) : le bbox de `numero` est correctement
    localisé et persisté dans `page-1.json`.
- **Jalon 8 — interface web (`cmd/jarvisweb`) : fait, validé end-to-end.**
  Stack tel que prévu dans ce document depuis le début : `net/http` +
  `chi` + `templ` + `HTMX`. Tourne en local aujourd'hui, pensé pour être
  hébergé tel quel plus tard (pas de dépendance à l'environnement local
  au-delà des URLs VLM/LLM passées en flags).
  - `internal/webapp` : `JobManager` suit les jobs en mémoire (perdus au
    redémarrage — acceptable, les résultats eux sont sur disque via
    `internal/store`). `Runner` est l'interface minimale
    (`Run(ctx, reg, path) (pipeline.Result, error)`) — `pipeline.Pipeline`
    la satisfait déjà par typage structurel, aucun adaptateur nécessaire.
    Chaque soumission tourne dans sa propre goroutine ; `Get`/`Submit`
    retournent des copies (jamais le pointeur interne) pour éviter tout
    accès concurrent aux champs d'un job en cours de traitement — un vrai
    data race a été détecté par `-race` et corrigé pendant le
    développement (copie prise avant tout partage entre goroutines,
    plutôt qu'après).
  - `cmd/jarvisweb` : formulaire d'upload (`GET /`), soumission
    (`POST /jobs`), suivi (`GET /jobs/{id}`). Poll HTMX : le fragment
    "pending"/"running" se ré-interroge lui-même
    (`hx-trigger="load delay:1.5s"` sur l'élément qu'il remplace via
    `hx-swap="outerHTML"`) ; le fragment terminal (`done`/`failed`) ne
    porte plus cet attribut, donc le polling s'arrête naturellement.
    L'affichage des champs extraits est **générique** : chaque page est
    aplatie en `FieldView` via `extraction.IsFieldNode` (exporté depuis
    `internal/extraction`, déjà utilisé par `LowConfidenceFields` et
    `AttachBBoxes` — pas une troisième implémentation de la même
    détection), donc un nouveau type de document enregistré s'affiche
    sans toucher au web.
  - HTMX vendoré localement (`cmd/jarvisweb/static/htmx.min.js`, embarqué
    dans le binaire via `//go:embed`) : aucun appel réseau au chargement
    de la page, cohérent avec "tourne entièrement en local".
  - Persistance optionnelle (`--out-dir`) : réutilise exactement
    `internal/store` (mêmes `document.json`/`page-N.json`/`runs.jsonl`
    que `jarvis process --out-dir`) via `JobManager.OnFinish`.
  - Testé : `internal/webapp` unitaire (dont concurrence, `-race`) ;
    `cmd/jarvisweb` unitaire (handlers via `httptest`, upload
    multipart, polling jusqu'à l'état terminal, doc-type inconnu,
    fichier manquant) ; **bout en bout réel** : serveur `jarvisweb`
    lancé en local, upload de `native.pdf` par `curl -F`, poll jusqu'à
    `status-done`, champs corrects affichés avec confiance/extrait
    source/bbox, persistance sur disque vérifiée. Une première tentative
    avec une mauvaise URL de serveur LLM a été observée dans
    `runs.jsonl` à côté de la tentative réussie — validation involontaire
    mais bienvenue du log de rejeu (jalon 6).
  - Setup et usage : voir "Interface web" ci-dessous.
- **Jalon 9 — normes de code testées, migrations de structs persistées,
  embedding comme mécanisme d'héritage : fait.**
  - **Norme = un test.** Chaque règle d'architecture qu'on veut faire
    respecter s'écrit comme une fonction `Test...` normale (`go test
    ./...` les fait tourner avec le reste) plutôt que comme un outil ou
    une CI séparée — cohérent avec "primitives, pas de dépendances
    lourdes". Deux normes en place aujourd'hui, dans
    `internal/store/schema_norm_test.go` :
    1. `TestDocumentRecordSchema_ChangeRequiresMigration` /
       `TestPageRecordSchema_ChangeRequiresMigration` — un fingerprint
       (`reflect`, noms+types des champs exportés, embeddings aplatis
       comme `encoding/json`) de la forme courante de chaque struct
       persisté est comparé à une valeur enregistrée pour
       `CurrentDocumentRecordVersion`/`CurrentPageRecordVersion`. Un
       changement de forme sans bump de version fait échouer le test avec
       un message qui dit précisément quoi faire (incrémenter la
       constante, ajouter le fingerprint, enregistrer une Migration).
       **Vérifié en conditions réelles** : un champ ajouté sans bump de
       version pendant le développement a bien fait échouer le test avec
       ce message, avant d'être retiré.
    2. `TestDocumentRecord_EmbedsRecordMeta` /
       `TestPageRecord_EmbedsRecordMeta` — vérifie que l'embedding décrit
       ci-dessous n'a pas été défait par erreur.
  - **Mécanisme de migration** (`internal/store/migration.go`) — répond
    aussi à "lier des fonctions à une struct" : un registre
    `map[int]Migration` par struct persisté (`documentMigrations`,
    `pageMigrations`), chaque `Migration{Description, Apply}` associant
    une version de départ à sa fonction de conversion.
    `Description` est obligatoire (`TestMigrations_HaveNonEmptyDescriptions`)
    — c'est le "quoi faire" en langage humain exigé par le brief.
    `RecordMeta.SchemaVersion` (voir embedding) est, **par fichier**,
    l'équivalent de ce que le brief décrit pour une base partagée
    (stocker quel code/schéma a produit un enregistrement) — quand la
    bascule Atlas (jalon séparé, toujours en attente) arrivera, le même
    principe s'y transpose : une collection dédiée stockant la version de
    schéma appliquée, migrée par un job explicite, pas à la volée.
  - **Migration = acte de déploiement délibéré, jamais une lecture qui
    triche.** `ReadDocumentRecord`/`ReadPageRecord` **refusent** un
    enregistrement dont `schema_version` est en retard (erreur explicite
    "lance `jarvis migrate` d'abord") plutôt que de le migrer en
    silence. Seule la commande `jarvis migrate --out-dir DIR [--dry-run]`
    réécrit les fichiers — décision explicite de l'utilisateur, cf.
    échange sur ce jalon.
  - **Héritage → embedding.** Go n'a pas d'héritage ; l'équivalent
    idiomatique est la composition par embedding (promotion de champs,
    pas de "super()" ni de dispatch polymorphe au-delà des interfaces).
    `RecordMeta{SourceHash, SourcePath, DocType, ProcessedAt,
    SchemaVersion}` est embeddée dans `DocumentRecord` et `PageRecord`,
    qui dupliquaient ces cinq champs avant ce jalon. `encoding/json`
    aplatit les champs d'un embedding anonyme sans tag propre : **le
    format JSON sur disque n'a pas changé** (vérifié en écrivant puis
    inspectant un enregistrement). Portée volontairement limitée à
    `internal/store`, où la duplication existait réellement — pas de
    base spéculative pour les futurs types de `internal/doctype` tant
    qu'un vrai besoin ne s'est pas montré.
  - Testé : unitaire pour chaque morceau (fingerprint, migration,
    lecture, embedding) + preuve empirique que chaque norme échoue
    vraiment sur une vraie violation (struct modifié sans bump de
    version) avant d'être validée à l'état correct.
  - **Ajouter une nouvelle norme plus tard** : une fonction `Test...`
    dans le paquet concerné (pas de paquet `archtest` séparé tant qu'une
    seule norme ne suffit pas à en justifier un), qui échoue avec un
    message actionnable. Portée actuelle : uniquement les deux normes
    ci-dessus (décision explicite de l'utilisateur) — pas de norme sur
    les ports (ex. "chaque interface a un Fake") pour l'instant.
- **Jalon 10 — corpus de factures synthétiques réalistes + validation
  bout en bout : fait.** Toujours 100% synthétique (aucune vraie facture
  d'aucune entreprise — ni légalement ni techniquement accessible ici),
  mais pensé pour stresser le pipeline bien au-delà des fixtures
  minimales des jalons précédents (3 lignes de texte).
  - **Corpus** (`scripts/gen_fixtures.py`, généré dans
    `testdata/fixtures/`) :
    - `facture_multiligne.pdf` — page dense, tableau de lignes (4
      articles, colonnes avec traits), trois montants proches (Total HT/
      TVA/Total TTC).
    - `facture_multipage.pdf` — 2 pages : numéro+fournisseur page 1,
      tableau+total page 2, **aucun champ commun aux deux pages**
      (délibéré, voir finding ci-dessous).
    - `facture_scannee_realiste.pdf` — rendu image de
      `facture_multiligne.pdf`, légèrement pivoté (~2.5°) via une
      matrice de transformation PDF (`cm`) plutôt qu'un outil externe —
      simule un scan pas parfaitement droit.
    - `facture_ambigue.pdf` — 5 montants proches (sous-total, remise,
      base TVA, TVA, total TTC) : teste la désambiguïsation.
    - `facture_format_europeen.pdf` — montant au format `1 234,56 EUR`
      (espace milliers, virgule décimale).
  - **Tests déterministes ajoutés** (triage/bbox/parsing, aucun modèle
    requis) : classification native/scanné correcte sur tout le corpus,
    mots positionnés extraits sur la page dense avec `Total TTC` et
    `Total HT` résolus à des positions distinctes, rendu PNG réussi sur
    toutes les pages y compris la version pivotée. La séparation des
    champs entre les deux pages de `facture_multipage.pdf` est vérifiée
    explicitement (prémisse du finding ci-dessous).
  - **Validation réelle** (les deux serveurs locaux, comme aux jalons
    3/5/8) — trois findings, aucun caché :
    1. **Désambiguïsation : correcte.** `facture_multiligne.pdf` →
       `total_ttc = 215.64` (pas 179.70 ni 35.94). `facture_ambigue.pdf`
       (5 montants candidats) → `total_ttc = 570.00`, le bon, avec
       confiance 1.0.
    2. **Champ absent de la page : correctement signalé, jamais
       inventé.** Sur `facture_multipage.pdf` page 1 (pas de total),
       `total_ttc` revient avec `confidence: 0`, `source_snippet: ""`,
       `needs_review: true` — le mécanisme de confiance fonctionne
       exactement comme conçu sur un vrai cas de champ manquant, pas
       seulement en test unitaire.
    3. **Limite architecturale confirmée : "un JSON par page" ne relie
       pas les champs entre pages.** Sur ce document, le résultat page 1
       a numéro+fournisseur mais pas le total ; le résultat page 2 (dont
       l'extraction a échoué par ailleurs, cf. finding 4) aurait eu le
       total mais pas le numéro/fournisseur. Aucun mécanisme actuel ne
       fusionne les deux en un enregistrement Facture complet. Attendu
       compte tenu de la décision jalon 1, mais maintenant observé sur
       un cas réel plutôt que déduit en théorie — **décision à
       reprendre si des documents réels ont ce problème** (options :
       fusionner les extractions de toutes les pages d'un document avant
       un unique appel LLM, ou agréger après coup les champs non-nuls
       across pages).
    4. **Qwen3-8B peut générer un nombre de tokens très élevé et très
       variable avant de conclure, avec un schéma JSON contraint pourtant
       minuscule (3 champs).** `facture_multiligne.pdf` : 636 tokens
       générés, ~40s. `facture_ambigue.pdf` : 2614 tokens générés,
       ~200s, pour arriver à la même réponse en 3 champs — a fait
       expirer deux tentatives (90s puis 240s) avant d'aboutir avec un
       timeout de 600s. Explication la plus probable : le "thinking
       mode" de Qwen3 (activé par défaut dans son template de chat)
       n'est pas désactivé par `internal/llm.HTTPClient`, et la
       génération de raisonnement semble davantage s'étendre sur un
       contenu ambigu (5 montants candidats) que sur un contenu
       simplement dense (`facture_multiligne.pdf`, qui n'a qu'un seul
       total plausible malgré 3 montants affichés). Non corrigé dans ce
       jalon (pas demandé) — piste pour plus tard : désactiver le mode
       réflexion (`enable_thinking: false` ou équivalent
       `/no_think` selon ce que le template llama.cpp expose pour Qwen3)
       dans `HTTPClient`, ou relever `--llm-timeout` par défaut pour
       tolérer la variance observée.
  - Serveurs arrêtés proprement après chaque run (aucun processus
    résiduel).
- **Jalon 11 — correctifs des findings 3 et 4 du jalon 10 : fait, validé
  end-to-end sur les fixtures qui avaient révélé les problèmes.**
  - **Finding 4 (latence Qwen3) — confirmé et corrigé.** La piste notée
    au jalon 10 (`/no_think`) a été vérifiée empiriquement avant
    implémentation : même requête, même réponse correcte, 2614 tokens/
    ~200s → 156 tokens/~10s. `llm.HTTPClient.DisableThinking bool`
    (mécanisme générique, off par défaut, testé isolément) ; activé par
    défaut dans `cmd/jarvis`/`cmd/jarvisweb` puisque Qwen3 est le modèle
    d'extraction retenu. `--llm-timeout` par défaut relevé 120s → 180s
    en filet de sécurité (le vrai correctif reste `/no_think`).
    **Revalidé sur `facture_ambigue.pdf` via `jarvis process` réel :
    ~12s au lieu d'un timeout après 600s, même réponse (570.00).**
  - **Finding 3 (champs éclatés entre pages) — corrigé par fusion
    post-extraction (option retenue par l'utilisateur).** `un JSON par
    page` reste inchangé ; `extraction.MergePages(results, threshold)`
    ajoute une vue agrégée : pour chaque champ (`schema.Field`, y
    compris imbriqué, via `IsFieldNode`), garde la valeur à la
    confiance la plus haute à travers les pages. `pipeline.Result.
    Merged` (nouveau champ, calculé dans `Pipeline.Run`) ; surfacé dans
    la sortie `jarvis process` (`"merged"`) et dans l'UI web (section
    "Résumé document" avant le détail par page). Persisté dans
    `store.DocumentRecord.MergedExtraction` — **premier vrai exercice du
    mécanisme de migration du jalon 9**, pas seulement testé en
    isolation : `CurrentDocumentRecordVersion` 1 → 2, fingerprint mis à
    jour, `Migration` enregistrée (purement additive : un enregistrement
    v1 n'a pas la clé `merged_extraction`, elle décode simplement à nil).
    Le test de norme a échoué comme prévu avant la mise à jour du
    fingerprint, confirmant qu'il détecte vraiment les changements non
    accompagnés. **Revalidé sur `facture_multipage.pdf` via `jarvis
    process` réel : `merged.json` a désormais les 3 champs (numéro +
    fournisseur de la page 1, total de la page 2), `needs_review:
    false`.**
  - Option non retenue documentée pour mémoire : un seul appel LLM par
    document (texte concaténé) aurait réglé le problème plus
    directement mais serait revenu sur la décision "un JSON par page"
    et risquait le dépassement de contexte sur un document long.
  - Testé : unitaire pour chaque morceau (DisableThinking, MergePages y
    compris récursif sur des champs imbriqués, persistance,
    fingerprint/migration) + les deux revalidations réelles ci-dessus.
- **Jalon 12 — jobs web persistés dans MongoDB (`cmd/jarvisweb`) : code
  préparé et testé sans base réelle, connexion Atlas à valider dès
  l'accès donné par l'utilisateur.**
  - **Portée de l'exception vie privée** : voir "Contraintes non
    négociables" en tête de document — décision explicite de
    l'utilisateur, documents sources compris, uniquement pour le flux
    web. CLI et `internal/store` inchangés.
  - `internal/webapp.Store` : nouveau port
    (`Create`/`Get`/`Update`), même principe que tous les autres ports du
    projet. `FakeStore` (en mémoire, mutex) pour tous les tests métier —
    répond directement à la question de l'utilisateur ("comment mocker
    Mongo ?") : on ne mocke jamais le driver, on mocke notre interface.
    `MongoStore` (driver officiel `go.mongodb.org/mongo-driver/v2`) pour
    la prod — connecté et `Ping`é dès la construction (`NewMongoStore`),
    pour échouer au démarrage plutôt qu'au premier job. `Update` ne
    réécrit que statut/résultat/erreur via `$set` (jamais `Content`,
    déjà en base depuis `Create` — évite de retransmettre le PDF source
    à chaque transition de statut).
  - `Job.Path` (chemin déjà écrit sur disque) devient `Job.Content
    []byte` (les octets du PDF, persistés tels quels). Le pipeline reste
    basé sur des chemins de fichiers (`pdftotext`/`pdftoppm` en ont
    besoin) : `JobManager` matérialise `Content` dans un fichier
    temporaire sous `WorkDir` le temps du traitement, puis le supprime
    systématiquement (succès ou échec).
  - `cmd/jarvisweb` : upload lu en mémoire (plus d'écriture disque à la
    réception) ; `--mongo-uri` requis (mode local supprimé, décision
    explicite de l'utilisateur — "remplace complètement"),
    `--mongo-db`/`--mongo-collection` avec défauts raisonnables.
    `--out-dir` reste disponible comme **copie locale additionnelle**
    (`internal/store`, inchangé) — MongoDB est la source de vérité, la
    copie locale un filet de secours optionnel.
  - **Non testé contre une vraie base à ce stade** — `MongoStore` compile
    et son code a été relu avec soin (API du driver v2 vérifiée via `go
    doc`, pas devinée), mais seul `go run` contre une URI invalide a été
    vérifié (échec rapide et clair, cf. ci-dessous). Tests d'intégration
    réels et vérification bout en bout à faire une fois l'accès Atlas
    donné.
  - Un vrai data race a été détecté par `-race` et corrigé pendant le
    développement — dans le code de **test** cette fois (deux jobs
    soumis au même `fakeRunner` partagé, écriture concurrente non
    synchronisée d'un champ de suivi) : corrigé avec un mutex sur la
    fake, cohérent avec la discipline déjà appliquée au `JobManager`
    lui-même au jalon 8.
  - Testé : `FakeStore` (contrat Create/Get/Update), `JobManager`
    entièrement revu (matérialisation du contenu, nettoyage du fichier
    temporaire y compris en cas d'échec de traitement, résilience à un
    échec de `Store.Update` intermédiaire), handlers HTTP (upload en
    mémoire, `Store` remplacé par une fake). `go build` réel de
    `jarvisweb` + lancement contre une URI Mongo injoignable : échoue
    immédiatement avec un message explicite plutôt qu'un timeout
    silencieux ou un crash.
- **Jalon 13 — fusion en une seule application web (`cmd/jarvisapp`) :
  fait.** Demandé explicitement par l'utilisateur, préalable à l'épopée
  "ingestion automatique + bibliothèque de documents" (jalons 14+) :
  "regrouper toutes les pages qu'on a créées d'une seule application
  WEB" avant d'ajouter la suite.
  - `cmd/jarvisweb` (upload/suivi, jalons 8-12) et `cmd/codebrowser`
    (navigateur de code/tests, travail parallèle du jalon 12) retirés,
    remplacés par `cmd/jarvisapp` : un seul binaire, un seul port
    (`:8090`), une seule nav (Upload · Classes · Tests). Toute la
    logique métier sous-jacente est réutilisée telle quelle — aucun
    changement dans `internal/webapp`, `internal/codemap`,
    `internal/testmap`, `internal/testrunner` : le jalon 13 est de la
    plomberie de présentation, pas une réécriture.
  - `cmd/jarvisapp/templates` fusionne les deux jeux de templates
    (`layout.templ` commun, `upload.templ`+`job.templ` ex-jarvisweb,
    `classes.templ`+`tests.templ` ex-codebrowser) sous un seul
    `package templates` — deux collisions de noms révélées par le
    compilateur en les rassemblant : `FieldView` (renommé
    `FieldInfoView` côté classes, pour ne pas écraser le `FieldView`
    d'un champ extrait côté job) et `statusLabel` (renommé
    `testStatusLabel` côté tests, pour ne pas écraser le `statusLabel`
    d'un statut de job).
  - `Layout(title, active string)` : nouveau paramètre `active` pour
    surligner l'onglet courant dans la nav (`header nav a.active`),
    absent des deux layouts d'origine.
  - CSS des deux anciens layouts fusionné dans un seul `<style>`, sans
    doublon (`table`/`td,th`/`.muted`/`button` etc. étaient définis à
    l'identique des deux côtés) ; le correctif lisibilité du jalon
    "atelier de code" (`color-scheme: light` + couleur de texte
    explicite, cf. plus bas) est repris pour l'ensemble de l'appli — la
    page Upload utilisait encore l'ancien `color-scheme: light dark`
    bugué, non corrigée jusqu'ici faute d'avoir été signalée.
  - Testé : les tests HTTP de l'ex-`cmd/jarvisweb` portés tels quels
    (upload, statut de job, poll). Nouveaux tests pour le câblage propre
    à la fusion — pas une re-vérification des moteurs déjà testés en
    isolation (`internal/codemap`, `internal/testmap`,
    `internal/testrunner` ont leurs propres suites) : rendu de
    `/classes` et `/classes/detail` à partir d'un `Model` injecté
    directement (relation `Embeds` visible), rendu de `/tests` à partir
    de `Category` injectées, et une vraie invocation de `go test -json`
    sur un module synthétique via `POST /tests/run?pkg=...` pour valider
    le cache de résultats (`resultKey`/`recordResults`).
  - `go build ./...` + suite complète (`gofmt`, `go vet`, `go test
    ./... -race -tags=integration`) verts.
- **Jalon 14 — lanceur (`cmd/jarvis-launcher`) : fait, validé
  end-to-end.** Démarre en un geste VLM + LLM + `jarvisapp`, pour un
  raccourci dans le Dock ("comme ça je peux créer un raccourci dans ma
  barre d'app").
  - Pensé pour tourner **sans terminal** (double-clic depuis le Dock) :
    aucune dépendance à une variable d'environnement shell ou à un flag
    pour la configuration — tout vit dans `~/.jarvis/launcher.json`
    (créé avec les valeurs par défaut de `internal/launcher.
    DefaultConfig`, dérivées des chemins déjà documentés dans "Setup
    local complet", au premier lancement). Toute la sortie va dans
    `~/.jarvis/logs/{launcher,vlm,llm,jarvisapp}.log`, seul moyen de
    déboguer un lancement sans terminal.
  - **`MONGO_URI` n'est jamais deviné.** Résolu dans l'ordre : variable
    d'environnement (pratique en lancement depuis un terminal) puis, sur
    macOS, une boîte de dialogue native (`osascript display dialog`) —
    demandée une seule fois, la valeur saisie est aussitôt écrite dans
    le fichier de config (permissions restreintes à `0600`, le fichier
    contenant l'URI en clair). Hors macOS sans variable
    d'environnement : erreur explicite, pas de blocage silencieux.
  - `internal/launcher` (le cœur testable — TDD, comme partout ailleurs
    dans ce projet) :
    - `Config`/`DefaultConfig`/`LoadConfig`/`SaveConfig`/`EnsureConfig` :
      aucune valeur cachée — `DefaultConfig` est une fonction pure
      (chemins dérivés de `homeDir`/`repoDir` donnés, jamais lus depuis
      l'environnement), le fichier une fois écrit est la seule source de
      vérité relue ensuite.
    - `PortOpen`/`WaitHealthy` : évite de démarrer un second serveur si
      quelque chose écoute déjà sur le port (permet de mélanger lancement
      manuel et lanceur sans conflit), puis attend un vrai `200` sur
      `/health` (endpoint confirmé empiriquement sur un `llama-server`
      réel avant d'écrire le code, `{"status":"ok"}`) plutôt qu'un
      `sleep` fixe.
    - `ArgsForVLM`/`ArgsForLLM`/`ArgsForJarvisApp`/`ResolvePath` :
      construction pure des arguments — testée explicitement, pour
      qu'un flag manquant ou mal placé casse un test plutôt que d'être
      découvert en re-tapant les commandes à la main.
    - `StartProcess` : démarre un sous-processus avec stdout/stderr
      redirigés vers son fichier de log, sans bloquer.
    - `ParseOSAScriptTextReturned` : extraction pure de la réponse
      `osascript` (format `"button returned:OK, text returned:..."`),
      séparée de l'appel réel pour être testable sans déclencher une
      vraie boîte de dialogue.
  - `cmd/jarvis-launcher/main.go` : orchestration (non testée
    unitairement, comme les autres `main.go` de ce projet — la logique
    testable est déjà dans `internal/launcher`) — vérifie l'existence
    des poids modèles et des binaires (`llama-server` sur le PATH,
    `bin/jarvisapp` déjà construit) avant de démarrer quoi que ce soit,
    démarre VLM/LLM/jarvisapp (en réutilisant ce qui tourne déjà),
    attend que chacun soit prêt, ouvre le navigateur (`open`, macOS),
    puis bloque jusqu'à un signal d'arrêt ou jusqu'à ce qu'un des
    processus qu'il a lui-même démarrés s'arrête de façon inattendue —
    dans les deux cas, termine (`SIGTERM`) uniquement les processus
    qu'il a démarrés, jamais ceux détectés déjà en cours.
  - **Empaquetage `.app` macOS** (`packaging/macos/Info.plist` +
    `make package-app`) : structure minimale standard (pas d'outil
    tiers), non signée — premier lancement via clic droit > Ouvrir dans
    le Finder (Gatekeeper), ensuite glissable dans le Dock.
  - **Limite connue, assumée** : `jarvis-launcher` est un simple
    exécutable Unix enveloppé dans un `.app`, pas une vraie application
    Cocoa (pas de menu ni de gestion d'événements `NSApplication`). Le
    comportement du "Quit" depuis le menu contextuel du Dock peut donc
    être incohérent selon macOS — un arrêt forcé depuis le Moniteur
    d'activité reste le filet de secours si `SIGTERM` n'est pas délivré
    proprement. Non résolu ici (demanderait une vraie intégration Cocoa,
    hors scope "primitives, pas de framework lourd").
  - **Validé en conditions réelles, premier lancement inclus** :
    `~/.jarvis/launcher.json` inexistant supprimé avant le test,
    `MONGO_URI` exporté (pour éviter de déclencher la boîte de dialogue
    pendant un test automatisé) ; le lanceur a créé la config, détecté
    les deux `llama-server` VLM/LLM déjà en cours (réutilisés sans
    doublon), démarré `jarvisapp`, attendu qu'il soit prêt, et
    `curl http://127.0.0.1:8090/` a répondu `200` — le tout en moins de
    2s puisque VLM/LLM tournaient déjà. Fichier de config vérifié en
    `0600` après correctif (la première version l'écrivait en `0644`,
    trouvé avant commit).
  - Testé : suite `internal/launcher` complète (`-race`), + la
    validation réelle ci-dessus pour `cmd/jarvis-launcher` lui-même.
- **Jalon 15 — classification automatique à l'upload + correctif
  MongoDB : fait, validé end-to-end.** Demandé explicitement :
  "uploader un document et laisser le modèle trouver le type. Quand il
  a trouvé le type alors il essaye d'extraire les données."
  - **`internal/classify`** (nouveau port) : `Classifier.Classify(ctx,
    text, candidates) (Result, error)`, `Result{DocType, Confidence}`
    (`DocType` vide si rien ne correspond — jamais un type deviné).
    `LLMClassifier` réutilise le LLM d'extraction déjà en place (aucun
    nouveau modèle choisi) avec un **JSON Schema dont l'énumération de
    `doc_type` est construite dynamiquement** à partir des candidats du
    registre (`doctype.Registry.Registrations()`, nouvelle méthode) —
    décodage contraint à un nom de type connu ou `"unknown"`, jamais du
    texte libre ; une vérification défensive supplémentaire ignore quand
    même toute valeur hors de cette liste (jamais confiance aveugle
    dans une sortie de modèle). Texte envoyé borné à 4000 caractères
    (`DefaultMaxTextLength`) — la classification n'a besoin que d'un
    signal, pas du document entier.
  - **`pipeline.Pipeline.RunAuto(ctx, path)`** (nouveau, à côté de `Run`
    qui reste inchangé pour la CLI où le type est déjà connu) :
    factorise Triage+Parsing dans un helper `prepare()` partagé par les
    deux, classifie le texte fusionné de toutes les pages, puis
    extrait seulement si un type a été trouvé. `Result` gagne `DocType`
    et `ClassificationConfidence`. Aucun type reconnu = `Result` sans
    erreur, juste `Extraction` vide — cohérent avec "jamais de valeur
    inventée", pas un échec.
  - **`internal/webapp`** simplifié en conséquence : `Runner.Run(ctx,
    reg, path)` devient `Runner.RunAuto(ctx, path)` (plus de type
    imposé par l'appelant) ; `JobManager.Submit` perd son paramètre
    `docType` ; `Job.DocType` est vide jusqu'à la fin du traitement,
    renseigné depuis `result.DocType` dans `finish()`. Le registre n'est
    plus une dépendance de `JobManager` du tout (il vit désormais
    uniquement dans `pipeline.Pipeline`, côté classification).
  - **`cmd/jarvisapp`** : page Upload sans sélecteur de type — juste le
    fichier, un texte informatif ("Types reconnus aujourd'hui : ...").
    `job.templ` distingue maintenant trois issues pour un job terminé :
    type classifié (résultat affiché comme avant, plus la confiance de
    classification), aucun type reconnu (message explicite, pas de
    tableau vide déroutant), échec. **Chaque état affiche désormais
    "✓ Enregistré dans MongoDB (id: ...)"** dès la soumission — en
    réponse directe à l'utilisateur qui avait l'impression que les
    documents n'atteignaient pas la base.
  - **Bug réel trouvé et corrigé en testant un vrai upload bout en
    bout** (pas en relecture) : `MongoStore.Update` ne réécrivait jamais
    `doc_type` dans son `$set` — un reliquat du jalon 12, où le type
    était fixé une fois pour toutes à la soumission (choisi par
    l'utilisateur) et n'avait donc jamais besoin d'être mis à jour.
    Avec la classification automatique, `DocType` n'est connu qu'à la
    fin du traitement : `Update` l'oubliait, donc `GET /jobs/{id}`
    relisait toujours `doc_type: ""` depuis Mongo malgré une
    classification réussie (visible dans `result_json`, qui lui était
    bien à jour) — un upload de `facture_multiligne.pdf` (une vraie
    facture) affichait "Aucun type de document reconnu" à chaque
    rechargement de la page. Confirmé reproductible sur le serveur réel
    (3 tentatives, toujours faux), puis isolé : un appel direct à
    `LLMClassifier`/`Pipeline.RunAuto` donnait le bon résultat —
    la classification elle-même n'était jamais en cause, seule la
    persistance de son résultat l'était. Corrigé (`doc_type` ajouté au
    `$set`), reproduit en échec puis en succès avec un test dédié
    (`internal/webapp/mongo_store_test.go`, `-tags=integration`, ignoré
    si `MONGO_URI` n'est pas exporté) avant de considérer le correctif
    validé — **premiers tests automatisés de `MongoStore` contre une
    vraie base Atlas** (jusqu'ici seulement testé manuellement, cf.
    jalon 12).
  - **Validé en conditions réelles** : upload de `facture_multiligne.pdf`
    (vraie facture) → classifiée `facture` (confiance 1.00), champs
    extraits corrects, `doc_type` persisté et relu correctement depuis
    Mongo après le correctif. Upload d'un document non-facture généré
    pour l'occasion (rapport technique) → `Aucun type de document
    reconnu`, aucune extraction tentée, document tout de même enregistré.
    Les jobs de test créés pendant cette investigation ont été supprimés
    de la collection `jobs` réelle après coup (identifiants notés,
    supprimés un par un) pour ne pas polluer les données de
    l'utilisateur.
  - Testé : `internal/classify` (schéma à énumération dynamique, prompt,
    troncature, hallucination traitée en défense, erreurs LLM/JSON),
    `internal/pipeline` (`RunAuto` : classification puis extraction,
    type inconnu, Classifier/Registry manquants, erreurs), `internal/
    webapp` (`Submit` sans docType, `DocType` renseigné après coup),
    `cmd/jarvisapp` (upload sans sélecteur, rendu des trois issues,
    confirmation de persistance), `internal/webapp/mongo_store_test.go`
    (réel, cf. ci-dessus). Suite complète verte (`gofmt`, `go vet`, `go
    test ./... -race -tags=integration`, `MONGO_URI` exporté).
- **Jalon 16 — ingestion automatique par dossier surveillé : fait,
  validé end-to-end.** "Avoir un job qui tourne à chaque fois qu'un
  document est uploadé dans un folder." Réutilise entièrement le jalon
  15 (classification + extraction conditionnelle) — l'ingestion par
  dossier n'ajoute que la détection du nouveau fichier, pas un second
  chemin de traitement.
  - **`internal/watch.Watcher`** (nouveau) : sonde un dossier à
    intervalle régulier (`Interval`, défaut 5s) — **pas de dépendance de
    notification système** (`fsnotify` ou équivalent) : un simple
    `os.ReadDir` périodique suffit et reste remplaçable en un jour,
    cohérent avec "primitives, pas de dépendances lourdes".
  - **Pas d'état persistant nécessaire pour savoir quels fichiers sont
    "nouveaux"** : chaque fichier `*.pdf` trouvé est immédiatement
    déplacé (`os.Rename`, atomique) dans un sous-dossier `.processing/`
    avant même d'être lu — donc un fichier encore présent au sondage
    suivant est forcément nouveau, sans avoir à mémoriser une liste de
    fichiers déjà vus (qui n'aurait pas survécu à un redémarrage). Une
    fois traité, direction `processed/` (succès) ou `failed/` (échec —
    jamais retraité en boucle, jamais perdu). Une collision de nom dans
    `processed/`/`failed/` (même fichier redéposé plus tard) est
    suffixée par un horodatage plutôt que d'écraser la trace
    précédente.
  - `Watcher.OnFile(ctx, filename, content) error` est le seul point de
    contact avec le reste du système : câblé dans `cmd/jarvisapp` sur
    exactement le même `JobManager.Submit` que l'upload web — un
    document ingéré par le dossier suit rigoureusement le même chemin
    (Mongo → classification → extraction conditionnelle) et apparaît
    de façon identique dans le suivi des jobs, aucune logique dupliquée.
  - `cmd/jarvisapp` : `--watch-dir` (vide = désactivé, pas de dossier
    surveillé par défaut) et `--watch-interval` (défaut 5s). Lancé dans
    une goroutine dédiée au démarrage, en parallèle du serveur HTTP.
  - **Validé en conditions réelles** : un PDF déjà présent dans le
    dossier au démarrage est traité immédiatement (pas d'attente du
    premier intervalle) ; un second PDF déposé pendant que le serveur
    tourne est détecté au sondage suivant (3s dans ce test) — les deux
    finissent `status: done`, `doc_type: facture` correctement
    persisté (revalidant au passage le correctif Mongo du jalon 15),
    et les deux fichiers se retrouvent dans `processed/`. Jobs et
    fichiers de test supprimés après coup.
  - Testé : `internal/watch` (fichiers PDF traités et déplacés,
    fichiers non-PDF et sous-dossiers ignorés, échec de `OnFile` envoyé
    vers `failed/`, collision de nom non écrasante, arrêt propre sur
    annulation de contexte, traitement immédiat au démarrage) + la
    validation réelle ci-dessus pour le câblage dans `cmd/jarvisapp`.
- **Jalon 17 — bibliothèque de documents : fait, validé end-to-end.**
  "Une page dans laquelle je puisse naviguer dans tous mes documents par
  date [...] prévisualiser [...] ajouter des tags, changer le type [...]
  une barre de recherche [...] voir les éléments extraits." Un
  "document" de cette bibliothèque **est** un `webapp.Job` — même
  donnée que le suivi d'upload, juste une seconde porte d'entrée
  (naviguer par date/recherche plutôt que suivre l'upload qui vient de
  se terminer). Aucun nouveau modèle de données dupliqué.
  - **`internal/webapp.Store`** gagne `List(ctx, ListQuery)
    ([]Job, error)` (`ListQuery{Search, Limit}, Limit=0 ->
    DefaultListLimit=200`) — implémenté dans `FakeStore` (tri/filtre en
    mémoire) et `MongoStore` (`$regex` insensible à la casse sur
    `filename`/`doc_type`/`tags`, tri `created_at` décroissant ; pas
    d'index plein texte dédié, la collection est petite et `$regex`
    reste remplaçable en un jour si le volume grandit). `Job.Tags
    []string` (nouveau champ, purement organisationnel, aucune
    incidence sur le traitement) ; `Update` (Mongo) l'inclut désormais
    dans son `$set`.
  - **`pipeline.Pipeline.RunWithType(ctx, docType, path)`** (nouveau,
    à côté de `Run`/`RunAuto`) : résout `docType` via `Registry` puis
    délègue à `Run` — répond à "changer le type sur la base des types
    existants" en relançant une vraie extraction avec le type choisi,
    pas juste en réétiquetant le document. `webapp.Runner` gagne cette
    méthode dans son interface (satisfaite par `pipeline.Pipeline` par
    typage structurel, comme `RunAuto`).
  - **`JobManager`** gagne trois méthodes : `List` (délègue à
    `Store.List`), `SetTags(ctx, id, tags)` (charge, remplace `Tags`,
    persiste), `Reprocess(ctx, id, docType)` (recharge le job, passe en
    `StatusRunning`, **rematérialise `Content` déjà en base** — jamais
    redemandé à l'utilisateur — puis appelle `runner.RunWithType` de
    façon asynchrone, exactement comme `Submit`/`run` : mêmes
    transitions de statut, même `finish()`, aucune logique dupliquée).
  - **`cmd/jarvisapp`** : nouvelles routes `GET /documents` (liste +
    recherche via `?q=`), `GET /documents/{id}` (détail),
    `GET /documents/{id}/pdf` (octets bruts, `Content-Type:
    application/pdf`, prévisualisable directement dans un `<embed>`),
    `POST /documents/{id}/tags`, `POST /documents/{id}/reprocess`. Nav
    partagée : nouvel onglet "Documents".
  - **Réutilisation délibérée plutôt que duplication** : la page de
    détail affiche le statut/l'extraction via `templates.JobFragment`
    tel quel — celui déjà utilisé par le flux Upload. Un changement de
    type déclenche une ré-extraction asynchrone dont le suivi (pending
    → running → done, avec polling HTMX) passe par la route **existante**
    `GET /jobs/{id}` : aucun mécanisme de polling supplémentaire écrit
    pour la bibliothèque.
  - **Correctif d'affichage trouvé en testant réellement une
    ré-extraction** : `JobFragment` affichait "classification 0.00" à
    côté d'un type réattribué manuellement — `RunWithType` ne classifie
    jamais, `ClassificationConfidence` reste donc à sa valeur zéro, ce
    qui se lisait comme "le système n'est pas sûr que ce soit une
    facture" alors que l'utilisateur venait justement de le choisir
    explicitement. Corrigé : le libellé affiche "type assigné
    manuellement" quand `ClassificationConfidence == 0`, "classification
    X.XX" sinon — heuristique pragmatique (une vraie classification
    automatique à confiance exactement 0.00 est possible en théorie
    mais rejetée par construction : `RunAuto` ne retient un `DocType`
    que si le classifieur a positivement désigné un candidat).
  - **Validé en conditions réelles, bout en bout** : upload d'une
    facture réelle (`facture_ambigue.pdf`) → apparaît dans
    `GET /documents`, trouvable par recherche sur son nom de fichier ;
    aperçu PDF (`GET /documents/{id}/pdf`) confirmé octets bruts
    corrects (`%PDF-1.4...`) ; tags ajoutés (`urgent, a-verifier`) puis
    retrouvés par recherche sur le tag ; changement de type vers
    "facture" (le seul déjà enregistré, donc revalidant surtout le
    mécanisme plutôt qu'un vrai changement) déclenche une vraie
    ré-extraction LLM qui retrouve les mêmes valeurs correctes connues
    de ce document depuis le jalon 10 (`fournisseur: "Fournitures Bureau
    Plus"`, `numero: "2026-0055"`, `total_ttc: 570`). Document de test
    supprimé de la collection `jobs` réelle après coup.
  - Testé : `internal/webapp` (`FakeStore.List` — tri, filtre
    filename/doc_type/tags, sensibilité à la casse, limite ;
    `JobManager.Reprocess`/`SetTags`/`List`), `internal/webapp/
    mongo_store_test.go` (réel : `List` filtré+trié, `Update` persiste
    `Tags`), `internal/pipeline` (`RunWithType` : succès, type inconnu,
    Registry manquant), `cmd/jarvisapp` (les cinq routes, y compris
    filtrage par recherche et fragment de polling retourné par
    `reprocess`) + la validation réelle ci-dessus. Suite complète verte
    (`gofmt`, `go vet`, `go build`, `go test ./... -race
    -tags=integration`, `MONGO_URI` exporté).
- **Jalon 18 — suppression de documents + recherche élargie au contenu :
  fait, validé end-to-end.** Deux demandes : "pouvoir supprimer un
  document" et "une plus grande barre de recherche qui peut aussi
  chercher dans les documents".
  - **Suppression** : `Store.Delete(ctx, id) error` (nouveau, implémenté
    dans `FakeStore` et `MongoStore` — erreur explicite si `id`
    n'existe pas, jamais un succès silencieux sur rien à supprimer) ;
    `JobManager.Delete` délègue directement. **Ne touche pas à la copie
    locale additionnelle (`--out-dir`)** — celle-ci reste un filet de
    secours indépendant, jamais purgé automatiquement (décision
    assumée, pas creusée davantage faute de demande explicite).
    `DELETE /documents/{id}` (bouton `hx-delete` + `hx-confirm` côté
    liste ET détail — confirmation navigateur avant une action
    irréversible) répond avec l'en-tête `HX-Redirect: /documents` plutôt
    qu'un fragment : que l'appel vienne de la liste ou du détail, HTMX
    fait naviguer vers `/documents`, qui reflète alors l'état à jour —
    plus simple que retirer une ligne en place et gérer différemment
    selon l'origine de l'appel.
  - **Recherche élargie au contenu** : `pipeline.Result` gagne
    `SearchText string` — le texte du document (natif ou Markdown VLM,
    toutes pages confondues, via `concatPageTexts` déjà utilisé pour la
    classification, jalon 15) — renseigné par `Run` **et** `RunAuto`,
    y compris quand aucun type n'est reconnu ou que l'extraction échoue
    (dès que Triage+Parsing ont abouti : le texte d'un document existe
    indépendamment de sa classification). Recopié dans `Job.SearchText`
    à la fin du traitement (`finish()`, même mécanisme que `DocType`
    depuis le jalon 15) et persisté (`MongoStore` : champ `search_text`,
    inclus dans le `$set` de `Update`) ; `ListQuery.Search` /
    `Store.List` (`FakeStore` et `MongoStore`, `$or` regex) l'incluent
    désormais en plus de filename/doc_type/tags — toujours pas d'index
    plein texte dédié (même décision assumée qu'au jalon 17).
  - **Grande barre de recherche** : nouvelle classe CSS `.search-bar`
    (pleine largeur, police et padding agrandis) remplace le petit champ
    du jalon 17 ; placeholder mis à jour pour indiquer que le contenu du
    document est aussi cherché.
  - **Validé en conditions réelles** : upload d'une facture réelle
    (`facture_multiligne.pdf`) → trouvée par recherche sur "Republique"
    (l'adresse du fournisseur, dans le corps du PDF, absente du nom de
    fichier/type/tags) et sur "Cartouche" (une ligne d'article) ;
    absente d'une recherche sur un mot ne figurant pas dans le
    document. `DELETE /documents/{id}` confirmé : en-tête
    `HX-Redirect: /documents` reçu, document introuvable ensuite (404
    sur le détail, absent de la recherche).
  - Testé : `internal/webapp` (`FakeStore.Delete`/`.List` sur
    `SearchText`, `JobManager.Delete`), `internal/webapp/
    mongo_store_test.go` (réel : `Delete`, `List` filtré sur
    `search_text`), `internal/pipeline` (`Run`/`RunAuto` renseignent
    `SearchText`, y compris document non classifié), `cmd/jarvisapp`
    (route `DELETE`, en-tête `HX-Redirect`, 404 sur id inconnu) + la
    validation réelle ci-dessus. Suite complète verte.
- **Jalon 19 — quatre nouveaux types de document : fait, validé
  end-to-end.** Proposition d'une liste de candidats (facture n'étant
  qu'un premier exemple, cf. brief initial "pièce d'identité,
  correspondance, document technique, etc."), l'utilisateur en a choisi
  quatre — délibérément un sous-ensemble qui inclut le cas le plus
  difficile pour la classification automatique (jalon 15) : deux types
  dont les champs ressemblent beaucoup à Facture.
  - `internal/doctype` : `Devis`, `BonCommande`, `PieceIdentite`,
    `Correspondance` (un fichier chacun, même forme que `Facture`) —
    aucun changement à `internal/schema` ni `internal/extraction`,
    exactement comme promis par la conception du registre depuis le
    jalon 4.
    - `Devis{Numero, Fournisseur, MontantTotal, DateValidite}`
    - `BonCommande{Numero, Fournisseur, Client, MontantTotal}`
    - `PieceIdentite{Nom, Prenom, DateNaissance, NumeroDocument,
      DateExpiration}`
    - `Correspondance{Expediteur, Destinataire, Date, Objet}`
  - **Descriptions volontairement écrites pour se distinguer
    explicitement** (le texte vu par le LLM de classification) :
    Facture = "paiement pour des biens/services **déjà livrés**",
    Devis = "proposition de prix **avant achat, pas encore payée**",
    BonCommande = "émis **par le client**, avant facturation". Sans
    cette distinction explicite dans les descriptions, la classification
    aurait pu confondre les trois (champs quasi identiques : numéro,
    fournisseur, montant).
  - **Un test existant s'est révélé brittle** en ajoutant ces types :
    `TestPipeline_RunAuto_ClassifiesThenExtracts` présumait que le
    registre par défaut ne contenait qu'un seul type (`facture`) —
    corrigé pour vérifier seulement que le candidat facture figure bien
    parmi les candidats envoyés au classifieur, sans présumer du nombre
    total. Un rappel utile : les tests qui dépendent de
    `doctype.NewDefaultRegistry()` ne doivent jamais présumer de sa
    taille exacte, elle grandira encore.
  - **Validé en conditions réelles, les quatre types, y compris le cas
    difficile** : quatre documents synthétiques générés pour
    l'occasion (mêmes primitives que `scripts/gen_fixtures.py`, non
    ajoutés au corpus permanent) — un devis, un bon de commande, une
    pièce d'identité, une correspondance. **Classification correcte à
    chaque fois** (`devis` confiance 1.00, `bon_commande` confiance
    1.00 — le devis et le bon de commande n'ont pas été confondus
    l'un avec l'autre ni avec facture — `piece_identite` confiance
    1.00, `correspondance` confiance 0.95), **extraction exacte pour
    chaque champ** des quatre types, aucune hallucination. Jobs de
    test supprimés de la collection `jobs` réelle après coup.
  - Testé : un fichier de test par type dans `internal/doctype` (miroir
    de `facture_test.go` : registration présente + description
    non-vide + schéma dérive sans erreur avec les propriétés
    attendues) + la validation réelle ci-dessus (le vrai test de ce
    jalon — la classification en conditions réelles, pas seulement la
    dérivation de schéma).
- **Jalon 20 — jobs orphelins après redémarrage + timestamp de début :
  fait, validé end-to-end.** Déclenché par un vrai incident signalé par
  l'utilisateur ("j'ai uploadé un nouveau document, et c'est vraiment
  très long !").
  - **Root cause trouvée en investiguant l'incident réel** (pas en
    relecture) : le document en question (`Devis 160-2026.pdf`, un vrai
    devis de l'utilisateur — bon test du jalon 19 en usage réel) était
    bloqué `status: running` avec un `finished_at` **déjà dans le
    passé** — signe d'une ré-extraction (`Reprocess`, jalon 17)
    interrompue par un redémarrage du serveur (probable pendant mes
    propres cycles de rebuild du jalon 19) : la goroutine qui aurait dû
    la terminer appartenait à l'ancien process, disparue avec lui.
    `JobManager` ne persiste aucun état de reprise, donc un tel job
    reste bloqué "running" **pour toujours**, avec un fragment qui
    continue de sonder dans le vide — ce que l'utilisateur percevait
    comme "très long" était en fait un job qui n'allait jamais aboutir.
    Corrigé pour ce document précis en relançant manuellement une
    ré-extraction (résultat correct obtenu : `devis`, tous les champs
    exacts) avant de corriger la cause.
  - **`ListQuery.Status Status`** (nouveau filtre, `FakeStore` +
    `MongoStore`) permet de retrouver les jobs dans un état exact.
  - **`JobManager.RecoverOrphaned(ctx) (int, error)`** — appelé une
    fois au démarrage de `cmd/jarvisapp` (avant d'accepter des
    requêtes) : tout job encore `StatusPending`/`StatusRunning` à ce
    moment-là appartenait par construction à un process précédent (ce
    process vient de démarrer) et ne peut jamais aboutir — marqué
    `StatusFailed` avec un message explicite ("interrompu par un
    redémarrage du serveur — relance-le"), plutôt que laissé bloqué
    silencieusement.
  - **`Job.StartedAt`** (nouveau champ, distinct de `CreatedAt`) :
    l'instant où le traitement **en cours** a commencé, réinitialisé à
    chaque tentative (`Submit` et `Reprocess` le renseignent
    séparément) — répond directement à "il faudrait ajouter un
    timestamp de début". Affiché dans `job.templ` : "démarré à
    HH:MM:SS" pendant pending/running, "démarré à HH:MM:SS, terminé en
    X.Xs" une fois terminé (succès, échec, ou type non reconnu) — donne
    enfin un repère visible pour remarquer un job resté "running" trop
    longtemps, exactement ce qui manquait pour ce diagnostic-ci.
  - **Validé en conditions réelles** : un job "orphelin" simulé
    (inséré directement en base avec `status: running`) a été détecté
    et marqué en échec dès le démarrage suivant de `jarvisapp`, avec le
    message explicatif visible sur sa page ; un vrai upload a bien
    affiché "démarré à HH:MM:SS" pendant le traitement puis "démarré à
    HH:MM:SS, terminé en 26s" une fois fini. Données de test supprimées
    de la collection `jobs` réelle après coup.
  - Testé : `internal/webapp` (`FakeStore.List` filtré par statut exact,
    `JobManager.RecoverOrphaned` — jobs pending/running marqués échec, done
    laissé intact, aucun orphelin = 0 ; `Submit`/`Reprocess` renseignent
    `StartedAt`, un `Reprocess` lui donne une valeur fraîche et
    postérieure à la première tentative), `internal/webapp/
    mongo_store_test.go` (réel : `List` filtré par statut) + la
    validation réelle ci-dessus.
  - **Analyse de la rapidité demandée séparément** (piste principale :
    paralléliser le traitement par page, VLM et LLM, puisque
    `llama-server` expose déjà 4 slots parallèles alors que
    `internal/parsing.Parser.ParsePages` et `internal/extraction.
    Extractor.ExtractPages` traitent les pages séquentiellement) —
    proposée à l'utilisateur, retenue : voir jalon 21.
- **Jalon 21 — traitement des pages en parallèle (VLM + extraction) :
  fait, validé end-to-end.** Suite directe de l'analyse de rapidité du
  jalon 20, retenue par l'utilisateur ("oui, les deux").
  - **`parsing.Parser.Concurrency`** et **`extraction.Extractor.
    Concurrency`** (nouveaux champs, même principe dans les deux
    paquets) : 0 ou 1 (par défaut) = séquentiel, comportement strictement
    inchangé par rapport aux jalons précédents (branché vers l'ancienne
    boucle simple, pas juste "goroutine unique" — zéro risque
    additionnel pour qui n'active pas l'option). `> 1` borne un pool de
    goroutines (sémaphore par canal) à ce nombre ; les résultats sont
    écrits par index (jamais un `append` concurrent) pour préserver
    l'ordre des pages malgré l'exécution parallèle. `Pipeline.
    Concurrency` (nouveau) transmet la même valeur aux deux étages.
  - **`--concurrency`** (CLI `jarvis process`/`jarvis parse` et
    `cmd/jarvisapp`), défaut **4** — aligné sur `n_slots = 4`, la valeur
    par défaut de `llama-server` observée dans ses logs de démarrage
    dans ce projet (aucun flag `--parallel` explicite dans le setup
    documenté ici). Contrairement à DPI/timeouts (déjà par défaut non
    nuls), ce n'est pas un paramètre de provenance : un défaut non nul
    est cohérent avec le reste de la CLI.
  - **Un vrai data race trouvé par `go test -race` en écrivant les
    tests de ce jalon**, pas en relecture : `llm.FakeClient` et
    `vlm.FakeClient` accumulaient `Calls` via un `append` non protégé —
    inoffensif tant que rien n'appelait ces fakes en parallèle, ce qui
    n'arrivait jamais avant ce jalon. Un test de parallélisme du jalon
    21 (`TestPipeline_Run_ConcurrencyThreadedToParsing`) l'a immédiatement
    fait échouer avec `-race`. Corrigé (mutex sur `Calls` dans les deux
    fakes) — même classe de bug que les races déjà trouvées et
    corrigées aux jalons 8 et 12, cette fois dans du code de test
    partagé plutôt que applicatif.
  - Les tests de parallélisme (dans les trois paquets) suivent le même
    schéma : un client fake qui piste son nombre d'appels **réellement
    simultanés** via un compteur atomique, échoue si la borne configurée
    est dépassée, et le test vérifie après coup que le maximum observé a
    bien atteint ≥ 2 — preuve positive qu'un vrai parallélisme a eu
    lieu, pas seulement qu'aucune erreur n'est remontée (un bug qui
    resterait strictement séquentiel malgré `Concurrency > 1`
    passerait un test qui se contenterait de vérifier l'absence
    d'erreur).
  - **Validé en conditions réelles, avec mesure** : un document natif de
    4 pages généré pour l'occasion, traité par `jarvis process --doc-type
    facture` contre les deux vrais serveurs — `--concurrency 1` :
    **~51s** ; `--concurrency 4` : **~35.5s** (environ 30% plus rapide).
    Résultats extraits strictement identiques entre les deux runs (diff
    vide), confirmant que la parallélisation ne change aucune valeur
    extraite. Gain réel mais **inférieur au x4 théorique** : la
    classification (jalon 15) reste un appel séquentiel avant
    l'extraction, et les 4 "slots" de `llama-server` partagent le même
    GPU Metal sous-jacent — pas 4 machines indépendantes, juste un
    meilleur pipelining des requêtes. Attendu, pas un signe de bug.
  - Testé : `internal/parsing`/`internal/extraction` (comportement
    séquentiel inchangé à `Concurrency` ≤ 1, parallélisme réel et borne
    respectée à `Concurrency` > 1, ordre des résultats préservé, contexte
    annulé retourne toujours une erreur même en mode parallèle),
    `internal/pipeline` (`Concurrency` bien transmis aux deux étages,
    pas seulement déclaré sur le champ) + la mesure réelle ci-dessus.
- **Jalon 21 bis — correction après retest sur de vrais documents scannés
  : fait, validé end-to-end.** Demandé explicitement ("Peux tu réessayer
  avec tous les documents qu'on a dans MongoDB pour voir si ça
  fonctionne") après l'upload d'un document réel resté "très long". Deux
  problèmes réels trouvés, distincts de tout ce que la validation
  synthétique du jalon 21 avait pu révéler — celle-ci ne portait que sur
  un document 100% texte natif, donc sans aucun appel VLM réel en
  parallèle, et avec un contenu par page trop court pour révéler quoi
  que ce soit côté LLM non plus.
  - **Finding 1 — `Pipeline.Concurrency` unique appliqué au VLM était
    dangereux.** Sur `Devis 160-2026.pdf` (5 pages scannées, tableaux de
    prix denses), `--concurrency 4` a fait échouer le serveur VLM :
    `HTTP 500 "failed to process mtmd chunk"` sur la première page,
    puis timeouts en cascade sur les suivantes (le serveur, débordé,
    n'a jamais répondu dans le délai). Isolé en testant une page seule,
    hors pipeline, hors concurrence : **156s pour une seule page**, déjà
    au-delà de l'ancien défaut `--vlm-timeout` de 120s. Deux causes
    distinctes, pas une seule : le VLM (appels multimodaux) ne supporte
    pas la concurrence sur ce matériel, et une page dense peut
    légitimement dépasser l'ancien timeout même seule.
  - **Finding 2 — la concurrence côté LLM aussi, mais seulement sur du
    contenu dense produit par le VLM.** Avec le VLM repassé à 1 (donc
    plus de finding 1), `--llm-concurrency 4` a fait échouer l'extraction
    sur 4 des 5 pages : `HTTP 500 "Context size has been exceeded"`.
    Vérifié isolément : la même page, envoyée seule au LLM sans aucune
    concurrence, s'extrait sans erreur en 31.8s. Donc pas une page trop
    grosse pour le contexte du serveur (8192 tokens/slot, confirmé via
    `/props` et `/slots` — largement suffisant pour ~900 tokens de
    contenu) : une vraie contention sous charge, propre à ce matériel,
    qui n'était simplement jamais apparue sur le document synthétique
    tout-texte-natif utilisé au jalon 21 (pages bien trop courtes pour
    la révéler).
  - **Correctif : `Pipeline.Concurrency` (un seul champ) scindé en
    `VLMConcurrency` et `LLMConcurrency` (`internal/pipeline/
    pipeline.go`), tous deux à défaut **1** (séquentiel) désormais —
    et non plus 4 pour le LLM.** `--concurrency` remplacé par
    `--vlm-concurrency`/`--llm-concurrency` dans `cmd/jarvis process`,
    `cmd/jarvis parse` (VLM seul) et `cmd/jarvisapp`. `--vlm-timeout`
    par défaut relevé **120s → 240s** aux trois mêmes endroits (même
    logique que le jalon 11 sur `--llm-timeout`, "filet de sécurité",
    le vrai enseignement restant "ne pas paralléliser à l'aveugle sur du
    matériel non caractérisé"). Le gain de ~30% mesuré au jalon 21 sur
    du texte natif court reste valable pour qui le sait et relève
    explicitement `--llm-concurrency` en connaissance de son profil de
    contenu — mais ce n'est plus la valeur par défaut, faute de savoir
    caractériser à l'avance "contenu assez dense pour poser problème".
    Nouveau test `TestPipeline_Run_VLMAndLLMConcurrencyAreIndependent`
    (`internal/pipeline/pipeline_test.go`) : preuve que les deux champs
    sont bien indépendants (`VLMConcurrency=1` reste séquentiel pendant
    que `LLMConcurrency=3` parallélise sur le même `Run`), pas seulement
    documentée.
  - **Finding 3 (trouvé en revalidant les findings 1 et 2) — une page en
    échec VLM disparaissait silencieusement de `Result.Extraction`, sans
    aucun signal.** `Merge()` (jalon 5) exclut délibérément une page dont
    le parsing VLM a échoué — décision correcte en soi ("pas de fallback
    silencieux sur un texte vide ou inventé"). Mais en aval, ni la sortie
    CLI (`jarvis process`) ni l'UI web (`cmd/jarvisapp/viewmodel.go`,
    `ResultView.Pages`) ne construisent leurs vues à partir d'autre chose
    que `Result.Extraction` — qui ne contenait alors tout simplement
    aucune entrée pour cette page. Concrètement : sur `Devis
    160-2026.pdf`, la page 2 (un tableau de lignes de devis, ~1100€ de
    postes) a réellement échoué une fois au VLM lors d'un run complet du
    pipeline (probablement transitoire — la même page, testée seule
    juste après, a réussi sans erreur), et le document s'est quand même
    affiché comme un succès classifié, avec 4 pages sur 5 sans qu'aucune
    trace de la page manquante n'apparaisse nulle part. Corrigé :
    `pipeline.withVLMFailures` (`internal/pipeline/merge.go`) complète
    `Result.Extraction` avec une entrée `Failed: true` (raison VLM
    incluse) pour toute page exclue par `Merge`, appelé depuis `Run` et
    `RunAuto` juste après l'étage Extraction — cohérent avec la façon
    dont un échec d'extraction LLM est déjà signalé ailleurs. Testé :
    `internal/pipeline/merge_test.go` (`withVLMFailures` isolément) +
    `TestPipeline_Run_VLMFailureOnOnePage_StillSurfacedInExtraction`
    (bout en bout, avec assertion que le LLM n'est jamais appelé pour la
    page manquante — toujours "jamais de valeur inventée").
  - **Revalidé en conditions réelles, sur le document qui avait
    initialement révélé le problème** : `Devis 160-2026.pdf` (5 pages
    scannées) traité de bout en bout avec `VLMConcurrency=1`,
    `LLMConcurrency=1`, `--vlm-timeout 240s`, via le pipeline réel
    contre les deux serveurs — classification `devis` (confiance 0.99,
    cohérent avec le type assigné manuellement au jalon 20),
    ~1068s (~18 min, cohérent avec 5 pages denses à 150-230s/page côté
    VLM), 5 pages extraites, aucune erreur.
  - **Leçon retenue pour la suite** : une validation "réelle" qui ne
    couvre qu'un seul profil de contenu (ici : texte natif court) n'est
    pas une validation réelle du système — elle valide ce profil-là.
    Le parallélisme suffisamment sûr pour être un défaut doit être
    revalidé sur le pire profil de contenu attendu (page scannée dense),
    pas seulement sur le cas le plus simple à générer synthétiquement.
- **Jalon 22 — refonte de l'interface web (bibliothèque, vue détail,
  texte OCR et analyse LLM conservés) : fait, validé sur les documents
  réels, en attente de validation utilisateur.** Demandé : "redesign
  the different views in a more modern layout", miniatures dans
  Documents, vue détail avec l'aperçu à gauche et les informations à
  droite, et "keep the OCR version of the document and the LLM analysis
  in the page (and in the DB)".
  - **Ce qui manquait réellement en base** (vérifié avant de coder) :
    l'analyse LLM était déjà entièrement persistée (`result_json` :
    JSON par page, fusion, modèle, prompt), le Markdown VLM aussi
    (`Result.Parsing`). **Le texte des pages natives, lui, n'existait
    que concaténé dans `search_text`, sans frontière de page.**
    `pipeline.Result.Pages []PageContent` (nouveau) conserve le texte de
    chaque page tel qu'envoyé au LLM, avec sa provenance (natif/VLM) —
    renseigné sur tous les chemins de `Run`/`RunAuto` dès que
    Triage+Parsing ont abouti (y compris extraction en échec ou type non
    reconnu). Persisté automatiquement via `result_json`, aucune
    migration. Un résultat antérieur n'a que le Markdown VLM : la vue le
    dit explicitement (ré-extraire capture le reste) plutôt que
    d'afficher un onglet vide.
  - **Miniatures** : `JobManager.Thumbnail(ctx, id)` rend la page 1 à
    `ThumbnailDPI` (40) via le port `parsing.Renderer` déjà existant
    (`PdftoppmRenderer`, aucun nouvel outil), **à la demande** puis la
    persiste via `Store.SetThumbnail` (nouveau, `$set` ciblé, jamais via
    `Update` — cf. ci-dessous). Les documents existants en obtiennent
    une au premier affichage, sans migration. Un échec de rendu n'est
    jamais mémorisé. `GET /documents/{id}/thumbnail` (`Cache-Control`
    long, la miniature d'un document ne change pas).
  - **`ListQuery.SummaryOnly`** : la liste chargeait jusqu'à 200 PDF
    complets (+ résultats) pour n'afficher que des métadonnées.
    `MongoStore` projette désormais sans `content`/`result_json`/
    `thumbnail` ; la `FakeStore` retire aussi ces champs, pour qu'un
    appelant qui en dépendrait par erreur échoue dès les tests unitaires.
    Opt-in, pas par défaut : `RecoverOrphaned` relit des jobs puis les
    repasse à `Update`, qui écraserait `result_json` avec un job
    tronqué — même raison pour laquelle la miniature a son propre
    `SetThumbnail`.
  - **UI** (`cmd/jarvisapp/templates`) : jeu de variables CSS avec thème
    clair **et** sombre (toutes les couleurs via variables — le bug
    "blanc sur blanc" de l'ex-codebrowser ne peut pas revenir), polices
    système (rien chargé depuis Internet). Importer : zone de
    glisser-déposer (l'input fichier recouvre la zone, aucun JS). Documents :
    grille de cartes avec miniature (`loading="lazy"`), type, statut,
    tags. Détail : `iframe` du PDF à gauche, volet droit (`DocumentPanel`,
    `GET /documents/{id}/panel`) à quatre onglets — **Données** (fusion,
    barre de confiance, extrait source), **Texte OCR** (par page, source +
    modèle), **Analyse LLM** (par page : champs, modèle, prompt, JSON
    brut), **Infos** (tags, changement de type, triage, suppression). Le
    volet se sonde lui-même pendant le traitement et la ré-extraction le
    remplace en place (plus de `JobFragment` sur la page détail).
    **La sortie du VLM est affichée comme du texte, jamais interprétée
    comme du HTML** (elle contient des `<table>` : c'est la sortie d'un
    modèle qui lit un PDF arbitraire) — testé explicitement. Le bouton
    "Rescanner le code" n'apparaît plus que sur Classes/Tests.
  - **Finding sur les données réelles** : `Devis 160-2026.pdf` tel que
    stocké dans Mongo date du run parallèle d'avant le jalon 21 bis
    (08:41) — 5 pages VLM en échec (`Context size has been exceeded`),
    aucune extraction. La revalidation du 21 bis était passée par la
    CLI, pas par l'UI : l'enregistrement n'a jamais été retraité.
    L'ancienne vue le masquait, la nouvelle l'affiche. À ré-extraire
    (~18 min, VLM séquentiel).
  - Testé : `internal/pipeline` (`Pages` sur Run mixte natif+VLM,
    extraction en échec, RunAuto non classé), `internal/webapp`
    (`SetThumbnail`, `SummaryOnly`, `Thumbnail` : rendu unique puis
    servi depuis le store, job inconnu, erreur de rendu non persistée,
    pas de Renderer), `internal/webapp/mongo_store_test.go` (réel,
    Atlas : miniature qui survit à `Update`, projection `SummaryOnly`),
    `cmd/jarvisapp` (miniature servie, grille, deux volets dans l'ordre,
    texte OCR échappé, provenance LLM, résultat antérieur, volet qui
    sonde/ne sonde plus). Suite complète verte (`gofmt`, `go vet`,
    `go test ./... -race -tags=integration`, `MONGO_URI` exporté).
    Validation visuelle : binaire lancé sur :8091 contre la vraie
    collection, captures Chrome headless des quatre vues (l'aperçu PDF
    n'est pas rendu en headless — pas de lecteur PDF intégré).
  - **Mesures VLM préliminaires (piste "rapidité", non implémentée)** —
    page 2 du Devis, dense : la **génération** domine (~2500 tokens de
    HTML de tableau fidèle, 250-370s), la lecture de l'image beaucoup
    moins (4158 tokens / ~60-90s à 200 DPI, 1587 tokens / ~21s à 1288 px).
    Réduire l'image dégrade la transcription ("toiture" → "toilette",
    une ligne de sous-total mal placée) pour un gain < 15% : **200 DPI
    conservé**. Le prompt natif d'olmOCR ne réduit pas la sortie. Le
    débit de génération chute run après run (10 → 6.8 tokens/s sur 4
    runs consécutifs) : **throttling thermique du MacBook Air (sans
    ventilateur)** — à contrôler dans toute comparaison. Pistes restantes :
    quantization plus légère (Q4_K_M, génération limitée par la bande
    passante mémoire) ; bbox des pages scannées via Apple Vision
    (prototype : 586 mots positionnés en 2.4s sur la même page, accents
    corrects, sur le Neural Engine donc sans concurrence avec le VLM).
- **Jalon 23 — pages enregistrées au fur et à mesure : fait, validé
  end-to-end (cf. mesure ci-dessous).** Question de l'utilisateur : "et
  si on envoyait les pages une par une ?" — c'était déjà le cas côté VLM
  (une requête par page, séquentiel depuis le 21 bis) ; ce qui manquait
  était d'**enregistrer et afficher chaque page dès qu'elle est lue**, au
  lieu d'attendre la fin du document (~18 min sans rien voir sur le
  Devis). Le temps total ne change pas, le temps avant de voir quelque
  chose passe de la durée du document à celle d'une page.
  - **`parsing.Parser.OnPage`** et **`extraction.Extractor.OnPage`** :
    rappel après chaque page terminée (échecs compris), avant la page
    suivante en séquentiel ; **sérialisé par le Parser/Extractor en mode
    parallèle** (mutex) — l'appelant, qui écrit en base, n'a pas à être
    sûr en concurrence. Testé en parallèle avec une map non protégée
    dans le rappel : `-race` détecterait un appel concurrent.
  - **`pipeline.Progress`** (`internal/pipeline/progress.go`) : étape
    (`parsing`/`classification`/`extraction`), `PageCount`,
    `ParseTotal/ParseDone`, `ExtractTotal/ExtractDone`, texte déjà
    disponible (`Pages`, même forme que `Result.Pages` : natif dès le
    triage, VLM au fil de l'eau) et `ParseFailures`. Émis après le
    triage puis après chaque page lue/extraite. **Chaque événement est un
    instantané indépendant** (tranches copiées) — testé : un événement
    conservé ne change pas quand les suivants arrivent.
  - **Signatures** : `RunAuto(ctx, path, onProgress)` et
    `RunWithType(ctx, docType, path, onProgress)` (nil accepté) —
    paramètre explicite plutôt qu'une valeur cachée dans le contexte.
    `Run` (CLI) inchangé. `webapp.Runner` suit.
  - **Persistance** : `Store.SetProgress(ctx, id, *Progress)` — écriture
    ciblée (`progress_json`, `$unset` pour nil), jamais via `Update`,
    même raison que `SetThumbnail`. `JobManager` enregistre chaque étape
    (`progressRecorder` ; un échec d'écriture est journalisé sans
    interrompre le traitement), efface l'avancement au début de chaque
    ré-extraction, et le **conserve ensuite** : un job interrompu par un
    redémarrage (`RecoverOrphaned`) garde les pages déjà lues. Exclu des
    listes `SummaryOnly`.
  - **La `FakeStore` mentait sur `Update`** (trouvé en écrivant les
    tests de ce jalon, introduit au jalon 22) : elle remplaçait le job
    entier, effaçant la miniature que `MongoStore.Update` ne touche pas.
    Corrigé — `FakeStore.Update` préserve désormais `Content`,
    `Thumbnail` et `Progress` comme Mongo, verrouillé par
    `TestFakeStore_Update_PreservesThumbnailAndProgress`. Sans ce
    correctif, un `finish()` effaçant l'avancement serait passé
    inaperçu en test et aurait fonctionné en production par hasard.
  - **UI** : le volet d'un document en cours affiche l'étape ("Lecture
    OCR (VLM) 2/5", "Classification…", "Extraction des données (LLM)
    3/5"), une barre d'avancement et le **texte déjà lu** ; la carte de
    suivi de la page Importer affiche le même compteur et un lien "Suivre
    dans le document". Un document interrompu sans résultat garde son
    texte partiel dans l'onglet Texte OCR.
  - Testé : `internal/parsing`/`internal/extraction` (rappel par page,
    ordre, échecs, sérialisation en parallèle), `internal/pipeline`
    (séquence exacte d'événements sur un document mixte natif+VLM avec
    échec VLM, instantanés indépendants, `RunWithType` sans étape de
    classification), `internal/webapp` (Fake + Mongo réel : aller-retour,
    survie à `Update`, effacement ; `JobManager` : avancement visible
    pendant le traitement, effacé à la relance, conservé après
    `RecoverOrphaned`), `cmd/jarvisapp` (volet en cours : étape,
    compteur, texte déjà lu ; carte d'upload ; document interrompu). Suite
    complète verte (`-race -tags=integration`, `MONGO_URI` exporté).
  - **Validé en conditions réelles** (binaire lancé sur :8091 contre la
    collection `jobs_test`, vrais serveurs VLM/LLM) : pages 1-2 du Devis
    (scannées, denses). Upload 23:02:00 → **page 1 lisible dans le volet à
    23:05:01 (2 min 54 s)**, page 2 terminée à 23:08:58, extraction,
    terminé à 23:09:29 (7 min 25 s) — l'avancement stocké est resté
    cohérent à chaque étape et conservé après la fin. Job de test supprimé.
  - **Finding (hors périmètre, non corrigé) : la page 2 a dépassé le
    `--vlm-timeout` de 240 s** (`context deadline exceeded`), sur une
    machine chaude après une soirée de benchmarks — cette même page a
    pris 252 à 463 s aux mesures du jalon 22 selon l'état thermique. Le
    défaut du 21 bis est donc trop juste pour une page dense sur ce Mac.
    Le suivi page par page l'a rendu visible immédiatement (erreur
    affichée sur la page concernée pendant que le reste continuait).
    **Défaut `--vlm-timeout` relevé 240 s → 600 s** (CLI `process`/
    `parse` et `cmd/jarvisapp`, accord de l'utilisateur) : marge au-dessus
    du pire cas mesuré (463 s), toujours un filet contre une génération
    qui ne s'arrêterait pas (cf. page blanche, jalon 3). Pistes de fond
    inchangées : Q4_K_M, et/ou la machine dédiée évoquée par
    l'utilisateur. Détail cosmétique relevé au
    passage : le message d'erreur VLM est préfixé deux fois
    (`vlm: vlm: ...`).
- **Jalon 24 — Classes en fiches UML + code coloré, modèle de données
  navigable, code des tests : fait, en attente de validation
  utilisateur.** Demandé : "une représentation plus graphique des objets
  avec le détail du code pour les générer [...] le code couleur par
  défaut de Visual Studio Code [...] retirer tout ce qui est répétitif
  github...Jarvis [...] une représentation graphique du modèle de données
  dans lequel je pourrais naviguer [...] voir le code du test avec aussi
  le code couleur".
  - **`internal/highlight`** (nouveau, bibliothèque standard seule —
    `go/scanner`) : coloration Go aux couleurs de VS Code Dark+
    (mots-clés `#569cd6`, contrôle `#c586c0`, types `#4ec9b0`, fonctions
    `#dcdcaa`, variables `#9cdcfe`, chaînes `#ce9178`, nombres `#b5cea8`,
    commentaires `#6a9955`). Classification lexicale comme la grammaire
    TextMate de VS Code (pas de jetons sémantiques) : nom après `type`/
    `func`, appel suivi de `(`, sélecteur après un package importé
    (alias compris, imports détectés dans la source), type connu hors
    position de nom (`Result *Result` : le premier est un champ). La
    concaténation des jetons reproduit exactement la source (testé).
    Les blocs de code restent sombres quel que soit le thème de l'app
    (le rendu VS Code reconnaissable) ; tabulations affichées en 4
    espaces (une tabulation dans un `<pre>` s'alignait sur un taquet
    décalé par la gouttière des numéros de ligne — trouvé sur capture).
  - **`internal/codemap`** : types écrits courts (`[]extraction.Result`,
    non qualifiés dans leur propre package — plus de chemin d'import
    complet), texte source (doc comprise) + fichier:ligne de chaque type
    et méthode, `FieldInfo.Refs/Many/Optional` (types du module
    référencés par un champ, à travers pointeurs/tranches/maps/génériques,
    cardinalité), `Model.ModulePath` + `ShortPath`, `Package.ImportNames`.
    **Trou comblé au passage** : les méthodes d'une interface n'étaient
    jamais listées (portées par le type sous-jacent, pas par le type
    nommé) — fiches et diagramme vides pour toute interface.
  - **`internal/testmap`** : `TestFunc.Source` (doc comprise) et
    `Imports` (noms d'import du fichier, pour la coloration).
  - **`internal/diagram`** (nouveau, fonction pure sur `codemap.Model`) :
    voisinage d'un type sur N sauts — ce qu'il contient à droite, ce qui
    le référence à gauche (couche = distance signée), ordre des colonnes
    par barycentre, flèches partant de la ligne du champ, arrivées
    réparties sur le bord de la cible (sinon convergence en un point et
    cardinalités superposées — trouvé sur capture), lignes masquées
    au-delà d'une limite sauf celles qui portent une flèche. Aucune
    bibliothèque de graphes ni JS externe : SVG rendu côté serveur, petit
    script de zoom/déplacement inline.
  - **UI** : **Classes** — barre latérale en chemins relatifs avec
    filtre, fiche UML (stéréotype, visibilité +/-, types de champs
    cliquables), relations (embed, implémente, implémenté par, référencé
    par), code source coloré de la déclaration et de chaque méthode.
    **Modèle** (nouvel onglet, `GET /model`) — diagramme centré sur un
    type, clic = recentrer, profondeur 1-3, interfaces implémentées en
    option, fiche UML du type central à droite. Type par défaut : celui
    qui contient le plus d'autres **structs** (`pipeline.Result` sur
    Jarvis) — ni le plus référencé (`schema.Field`, une brique), ni
    l'orchestrateur relié au plus d'interfaces (`Pipeline`), deux
    premiers choix écartés après capture. **Tests** — chemins relatifs,
    chaque test dépliable sur son code coloré (bouton ▶ hors du
    `<summary>` pour ne pas plier/déplier en lançant).
  - Testé : unitaire pour chaque paquet (`highlight` : classes et cas
    pièges ; `codemap` sur le module Jarvis lui-même ; `testmap` sur un
    module synthétique ; `diagram` sur un modèle construit à la main :
    côtés, cardinalités, ancrage sur la ligne du champ, profondeur,
    interfaces, non-chevauchement, limite de lignes, arrivées réparties,
    largeur d'en-tête) + `cmd/jarvisapp` (rendu des trois pages, liens,
    échappement du code, type par défaut). Suite complète verte
    (`-race -tags=integration`). Validation visuelle : binaire sur :8091
    (collection `jobs_test` — une instance sur la vraie collection
    marquerait en échec les jobs en cours de l'application principale au
    démarrage), captures Chrome headless des trois pages ; quatre défauts
    trouvés ainsi et corrigés (indentation, arrivées de flèches, type par
    défaut ×2, chevauchement d'en-tête).
- **Jalon 25 — tous les types de fichiers (remplacement de Google
  Drive) : fait, validé end-to-end (cf. mesure ci-dessous).** Demandé :
  "gérer également d'autres types de fichier [...] txt, doc, docx, ppt,
  pptx, excel (tous les types), etc. [...] Vérifie que la preview
  fonctionne pour chaque type de document." Décisions de l'utilisateur
  (questions posées) : **LibreOffice installé** (`brew install --cask
  libreoffice`, MPL, local) ; types en plus : images, texte et données,
  e-mails `.eml`, et **tout le reste stocké tel quel** ; **tous les
  documents lisibles passent par classification + extraction** comme
  les PDF.
  - **Principe : une version PDF par fichier.** `internal/formats`
    (nouveau) : `Detect(nom, premiers octets)` → famille (`pdf`, `word`,
    `slides`, `sheet`, `csv`, `text`, `html`, `image`, `email`, `other`)
    + MIME ; l'extension fait foi, sauf une signature PDF ; sans
    extension connue, le contenu tranche (PDF, image, texte UTF-8 ou
    Windows-1252, sinon stocké). Port `Converter` → `Rendition{PDF,
    Preview}` ; `LocalConverter` : LibreOffice (profil dédié — sinon
    échec silencieux si l'utilisateur a LibreOffice ouvert ; une instance
    à la fois ; délai 3 min) pour Word/présentations/tableurs (+ aperçu
    HTML de toutes les feuilles), CSV mis en tableau par Jarvis puis
    PDF, texte ré-encodé en UTF-8 puis PDF (import "Text (encoded)"),
    e-mail et page web **convertis via leur texte, jamais leur HTML**
    (LibreOffice irait chercher les images distantes — pixels de suivi,
    données hors de la machine) ; `sips` pour les images, **normalisées
    en page A4** (2400 px à 205 DPI — sinon une photo de 4000 px devient
    une page de 1,4 m rendue à 200 DPI pour le VLM), avec aperçu JPEG
    pour HEIC/TIFF/BMP. Le pipeline (triage → VLM → LLM), les miniatures
    et la recherche fonctionnent sur la version PDF **sans avoir été
    modifiés**. Deux pièges LibreOffice trouvés en testant : un `.html`
    s'ouvre en "Writer/Web", sans export Word/PDF (import `HTML
    (StarWriter)` imposé) ; LibreOffice **sort en 0 même quand la
    conversion échoue** ("source file could not be loaded") — c'est
    l'absence du fichier produit qui fait foi, testé sur un docx tronqué.
  - **Deux paquets confiés à des agents en parallèle** (proposition de
    l'utilisateur, chacun dans un worktree isolé, spécification d'API
    imposée, TDD, stdlib seule) puis intégrés : `internal/email`
    (RFC 5322/MIME écrit à la main — `textproto`/`multipart`
    abandonnent tout le message sur une ligne malformée ; base64/QP,
    RFC 2047/2231, jeux de caractères Latin-1/9/Windows-1252 en tables,
    noms de pièces jointes réduits à leur dernier composant, 17 `.eml`
    de test, fuzzing) et `internal/textview` (décodage UTF-8/UTF-16/
    Windows-1252, détection texte/binaire, CSV à séparateur deviné — `;`
    des exports Excel français sans confondre les décimales `12,50`).
  - **Stockage : fichiers dans GridFS** (bucket `<collection>_files`,
    même driver) — la limite de 16 Mo d'un document MongoDB aurait
    bloqué tout fichier lourd. `Store.WriteFile/ReadFile` (original,
    version PDF, aperçu), **`Get` ne charge plus le fichier** (le volet
    d'un document en cours le retéléchargeait depuis Atlas toutes les
    2 s), `Delete` retire aussi les fichiers ; les jobs d'avant ce jalon
    (PDF dans le champ `content`) restent lisibles sans migration.
    `Job` gagne `Format`, `MIME`, `Size` et `SourceHash` (SHA-256, la
    provenance du brief — la copie locale `--out-dir` l'utilise).
    `ListQuery.Format` (filtre par type ; un job sans format est un PDF).
  - **File d'attente globale** (`JobManager.Concurrency`, défaut 1) :
    déposer 20 fichiers d'un coup ne lance plus 20 traitements
    simultanés sur les modèles (cf. jalon 21 bis) ; les jobs attendent
    en `pending`, `StartedAt` au démarrage réel. La conversion n'a lieu
    qu'une fois : une ré-extraction réutilise la version PDF. Les
    fichiers seulement stockés se terminent sans conversion ni pipeline.
  - **Import** : plusieurs fichiers d'un coup, tous types, 512 Mio par
    fichier. **Dossier surveillé** : tous les fichiers sauf cachés,
    verrous d'Office (`~$`) et téléchargements en cours.
  - **Aperçus** (vue détail, volet gauche) : PDF fidèle (PDF, Word,
    présentations), tableau HTML de toutes les feuilles (tableurs), CSV
    en tableau, texte, page web, e-mail (en-têtes, corps, pièces
    jointes), image (JPEG de conversion pour HEIC/TIFF), fiche +
    téléchargement pour le reste. Les aperçus natifs affichent du
    contenu fourni par l'utilisateur : **servis avec une CSP stricte**
    (`default-src 'none'` + `sandbox` — ni script ni ressource distante)
    **dans une iframe en bac à sable**. Téléchargement de l'original
    partout (nom UTF-8 conservé, RFC 5987). Bibliothèque : badge
    d'extension, icône pour les fichiers sans miniature, filtres par type.
  - **Corpus de test** `testdata/formats/` (22 fichiers, un par format :
    docx, doc, odt, rtf, pptx, ppt, odp, xlsx, xls, ods, csv
    Windows-1252, txt, md, json, html, jpg, png, heic, tiff, eml
    multipart avec pièce jointe et en-têtes encodés, zip, pdf), généré
    par `scripts/gen_format_fixtures.sh` à partir de sources écrites à
    la main (aucun document personnel ; les formats vérifiés avec
    `file`). Piège du script lui-même trouvé par les tests : le CSV
    Windows-1252 importé avec le jeu de caractères UTF-8 (option 76 du
    filtre CSV) cassait les accents des tableurs générés.
  - Testé : unitaire (`formats` détection ; `webapp` stockage des
    fichiers, file d'attente, conversion une seule fois, fichiers
    stockés, miniatures, filtre par format ; `cmd/jarvisapp` import
    multiple, téléchargement, aperçu de chaque famille avec CSP,
    image/HEIC, vue détail par famille, grille ; `watch`) ;
    intégration : **conversion réelle des 16 formats convertibles** avec
    le texte attendu dans chaque PDF, aperçus des tableurs, images en
    page A4 sans couche texte, docx tronqué → erreur explicite ;
    `MongoStore` réel (**fichier de 17 Mio** via GridFS, écrasement,
    suppression, job ancien à contenu inline).
  - **Validé en conditions réelles** (binaire sur :8091, collection
    `jobs_test`, vrais VLM/LLM) : **les 22 fichiers du corpus importés en
    un seul envoi**, traités un par un par la file (00:15 → 00:30, 15
    min), **aucun échec**. Pour chacun : original téléchargeable, PDF
    servi (sauf le zip, voulu), aperçu natif (texte, Markdown, JSON, CSV,
    page web, e-mail, 3 tableurs), image (HEIC servi en JPEG), miniature
    (sauf le zip). **Les 13 déclinaisons de la même facture** (docx, doc,
    odt, rtf, pdf, pptx, ppt, odp, html, eml, json et les 4 images lues
    par le VLM, HEIC compris) **classées `facture` avec les mêmes valeurs
    exactes** (Atelier Dubois SARL, FAC-2026-0917, 2317,20). Relevé
    bancaire et liste de courses : aucun type, correct (type non
    enregistré). Captures Chrome headless de chaque famille (le PDF en
    iframe n'y est pas rendu : vérifié en extrayant le texte des PDF
    servis). Données de test supprimées ensuite.
  - **Deux défauts trouvés par cette validation, corrigés** : (1) **en
    mode sombre, les aperçus natifs étaient illisibles** — la page
    d'aperçu déclarait `color-scheme: light dark` dans une iframe à fond
    blanc, le navigateur passait le texte en clair (cellules du CSV,
    en-têtes de l'e-mail invisibles) ; couleurs claires imposées, testé.
    (2) Le pixel de suivi de l'e-mail de test, **bien bloqué par la
    CSP**, s'affichait comme une image cassée : les images distantes sont
    masquées.
  - **Constat, non corrigé** : le décodage d'un HEIC par `sips` passe par
    le matériel graphique — **49 s quand le VLM occupe le GPU**, moins
    d'une seconde sinon. Sans effet en usage normal (la file d'attente
    ne convertit qu'un fichier à la fois, quand aucun autre traitement ne
    tourne) ; à garder en tête si la file passe à plusieurs documents
    simultanés.
- **Jalons 26-27 — tickets + agent d'analyse local : faits, validés sur
  un vrai ticket, en attente de validation utilisateur.** Demandé :
  "que mon application s'auto-écrive : un outil de ticketing où je crée
  un ticket [...] et un agent LLM local le prend, l'analyse, le développe,
  le teste et le déploie." Proposition faite (cycle, garde-fous, choix du
  modèle, découpage en jalons 26-29) et décisions de l'utilisateur :
  **deux validations humaines** (le plan, puis le diff avant
  déploiement ; déploiement automatique éventuellement plus tard pour les
  petits tickets) ; commencer par les jalons 26-27.
  - **Faisabilité vérifiée avant de coder** : le Qwen3-8B déjà servi
    appelle correctement un outil via llama.cpp (API compatible OpenAI,
    `tools`/`tool_calls`) en ~4 s. Mais le Mac est plein (0,08 Go libre
    sur 24 Go avec VLM + LLM chargés) : le modèle de code du jalon 28
    tournera sur la machine dédiée évoquée par l'utilisateur (i9, 64 Go ;
    piste à mesurer : un modèle de code "à experts" type
    Qwen3-Coder-30B-A3B, ~3 G paramètres actifs par jeton, envisageable
    même sur CPU — choix à argumenter et valider, comme les autres).
  - **`internal/tickets`** (nouveau) : `Ticket` (titre, besoin, critères
    d'acceptation, statut, plan, fil d'événements), machine à états
    (`brouillon → analyse → plan_a_valider → plan_valide`, révision et
    relance possibles, annulé = clos), fil **en ajout seul** (`$push`
    atomique : un `Update` ne peut pas perdre une étape écrite par
    l'agent entre-temps), `FakeStore` + `MongoStore` (collection
    `tickets`). `Manager` : création, analyse en arrière-plan, révision
    (l'agent reçoit son plan précédent et les commentaires écrits
    depuis), validation, annulation, reprise au démarrage (analyse
    interrompue → échec).
  - **`internal/gate`** (nouveau) : file d'accès aux modèles **partagée**
    entre documents (`JobManager.Gate`) et tickets — les deux
    n'appellent jamais le LLM en même temps (cf. jalon 21 bis).
  - **`internal/agent`** (nouveau) : boucle d'agent écrite en Go (pas de
    framework — primitives, testable avec un modèle factice). **Aucun
    terminal** : quatre outils en lecture seule (`list_files`,
    `read_file`, `search`, `propose_plan`), **confinés au dépôt** (refus
    de `..`, chemins absolus, `.git`, binaires/données, et d'un lien
    symbolique vers l'extérieur — testé). Budget de contexte : le
    serveur a 8192 jetons, les anciennes sorties d'outils sont compactées
    (la plus récente reste intacte), sorties tronquées, limite d'étapes
    puis dernière chance où seul `propose_plan` est offert. Contexte du
    projet = début de CLAUDE.md jusqu'à "État des jalons" (4 000 car.).
    `HTTPModel` : format d'appels d'outils compatible OpenAI. Flags
    `--agent-url`/`--agent-model` (défaut : le LLM actuel — il suffira
    de pointer vers la machine dédiée), `--agent-context-chars`,
    `--tickets-collection`.
  - **UI** : onglet **Tickets** (création, liste avec statuts) ; page
    d'un ticket : besoin, critères, actions selon l'étape (lancer
    l'analyse, valider, demander une révision, annuler), **plan rendu
    échappé** (sortie d'un modèle : seuls les titres `##` deviennent des
    `<h4>`, testé avec un `<script>`), fil en direct (chaque action de
    l'agent, sa sortie repliée), commentaires.
  - **Validé sur un vrai ticket** ("Afficher le nombre de pages dans la
    grille des documents", 3 critères) — et **deux passes** : la
    première a révélé trois défauts **du harnais, pas du modèle** :
    l'agent a demandé 8 fois `templates/documents.html` (inexistant, le
    vrai est `documents.templ`) en recevant une erreur brute, jusqu'à la
    limite d'étapes (~18 min, plan vague) ; lire un dossier renvoyait un
    message absurde ; rien n'arrêtait un appel identique répété.
    Corrigés (TDD) : fichier introuvable → **fichiers au nom proche
    suggérés**, dossier → son contenu, **appel répété non réexécuté**
    (le modèle est prévenu, visible dans le fil), et le prompt explique
    les conventions (identifiants anglais, `.templ`). **Seconde passe sur
    le même ticket : 2 min 34 s, bon fichier trouvé, plan concret**
    (`PageCount` sur `DocumentRow`, affichage, cas zip). Il garde une
    erreur qu'une revue humaine voit aussitôt (propose de *calculer* les
    pages avec `pdfinfo` alors qu'elles sont connues au traitement) —
    exactement le rôle de la validation du plan. Leçon : **avec un
    modèle modeste, la qualité des outils (messages d'erreur qui
    orientent, garde-fous contre les boucles) pèse autant que le
    modèle.**
  - **Bug trouvé au passage, corrigé partout** : les heures étaient
    affichées en UTC (MongoDB rend les dates en UTC) — fil des tickets,
    liste, bibliothèque, vue détail, suivi, e-mails : heure locale, testé
    avec un fuseau fixé.
  - **Bug ancien trouvé par un test devenu intermittent, corrigé** :
    `JobManager` réécrivait le job à partir de sa copie prise au
    démarrage du traitement — des **tags posés pendant le traitement
    étaient effacés** à la fin, sans signal (plusieurs minutes de fenêtre
    pour un scan). La file d'attente du jalon 25 avait changé le minutage
    et rendu le test `TestHandleDocumentTags...` intermittent. Reproduit
    de façon déterministe (`TestJobManager_TagsSetDuringProcessingSurvive`)
    puis corrigé : le traitement écrit ses champs sur la version à jour du
    job (`save`). L'ancien test passe 100 fois sur 100.
  - Testé : `tickets` (machine à états, Fake, Mongo réel sur Atlas,
    Manager : étapes et plan, échec, révision, transitions, file
    partagée, reprise) ; `gate` ; `agent` (outils et confinement,
    boucle : enquête puis plan, prompt, réponse texte, limite d'étapes,
    erreur du modèle, compaction, appel répété, format HTTP) ; `webapp`
    (file partagée) ; `cmd/jarvisapp` (pages, création, analyse, plan
    échappé, fil, volet qui se sonde, actions, 409 sur transition
    refusée, heures locales). Suite complète verte (`-race
    -tags=integration`). Tickets de test supprimés.
  - **Suite prévue** : jalon 28 (l'agent développe dans une copie
    isolée — branche `ticket/<id>`, outils d'écriture confinés, tests
    exécutés sans `MONGO_URI`, diff soumis à revue), jalon 29
    (déploiement : fusion, reconstruction, redémarrage supervisé,
    retour arrière si l'application ne répond plus). Modèle de code sur
    la machine dédiée.
- **Jalon 28 — l'agent développe (POC) : mécanique faite et éprouvée sur le
  vrai système ; le développement réel échoue avec Qwen3-8B, comme
  anticipé.** Cadre posé par l'utilisateur : "on est sur le POC", modèle
  lent accepté, une vraie machine sera préparée — donc POC avec le
  Qwen3-8B déjà servi, aucun nouveau modèle téléchargé sans choix
  argumenté.
  - **`internal/workspace`** (nouveau) : copie de travail git par ticket
    (branche `ticket/<id>`, worktree hors du dépôt, `~/.jarvis/worktrees`),
    diff par rapport à main (fichiers nouveaux compris), commit sur la
    branche (auteur "Agent Jarvis"), suppression ; identifiants filtrés
    (ni `../`, ni option git). Toutes les commandes git sont lancées par
    Jarvis, jamais par l'agent ; main n'est jamais modifié ici. Testé sur
    un vrai dépôt git temporaire. **`Checker`** : vérifications (templ,
    gofmt, vet, build) et tests **dans un environnement vidé** (aucun
    secret — `MONGO_URI` compris —, `GOPROXY=off`), délai borné, **tout le
    groupe de processus tué au délai** (sinon le binaire de test lancé
    par `go test` survit) — testé, y compris un test qui dort une minute.
    Limite assumée et documentée : pas de vrai bac à sable (même
    utilisateur, réseau local possible) — le code écrit par l'agent
    s'exécute avant la revue humaine ; isolation réelle (conteneur/VM)
    prévue sur la machine dédiée. Vérification complète sur une copie
    neuve de main : 2 s de vérifications, 9 s de tests.
  - **`internal/agent`** : `DevTools` (lecture + `write_file`,
    `edit_file` à extrait exact et unique avec **lignes réelles proches
    montrées** si l'extrait est introuvable, `run_checks`, `run_tests` à
    motif de paquet relatif validé, `finish`) ; interdits : `go.mod`/
    `go.sum` (pas de dépendance nouvelle), `*_templ.go` (générés),
    CLAUDE.md, tout ce qui sort de la copie. **Boucle d'agent factorisée**
    (analyse et développement partagent compaction, refus des appels
    répétés — sauf tests/vérifications —, limite d'étapes, dernière
    chance). `Developer` : prompt TDD imposé (test, le voir échouer,
    implémenter, vert, vérifications, `finish`).
  - **`internal/tickets`** : étapes `developpement → diff_a_valider →
    accepte` (seconde validation humaine), relance depuis l'échec.
    Valider le plan lance le développement ; **Jarvis refait lui-même la
    vérification finale** (le modèle ne se juge pas) ; en échec, seconde
    tentative avec le rapport ; en succès, commit sur la branche et diff
    soumis à la revue ; un diff vide est un échec ; demander des
    changements relance l'agent avec le retour ; abandonner supprime copie
    et branche. `Branch`, `Diff`, `Report` persistés (Mongo réel testé).
  - **UI** : développement suivi en direct ; revue avec **diff coloré par
    fichier** (couleurs VS Code, **échappé** : c'est du code écrit par un
    modèle — testé avec un `<script>`), rapport de vérification, accepter /
    demander des changements / abandonner ; relancer le développement.
  - Flags : `--agent-dev` (défaut vrai), `--worktrees-dir`,
    **`--agent-timeout` (15 min par tour)** — le délai de l'extraction
    (180 s) a fait échouer le premier essai réel (tour de plus de 3 min).
  - **Essai réel** (ticket : reconnaître l'extension `.jpe` comme JPEG —
    une ligne dans `detect.go` plus un test) : **analyse réussie** (1 min
    47 s, bon fichier, bon plan) ; **développement en échec à chaque
    tentative** — alors que la recherche lui avait montré exactement les
    lignes à modifier, Qwen3-8B **réécrit le fichier entier**
    (`write_file`, 12 800 caractères), réponse coupée par le contexte de
    8192 jetons, appel d'outil au JSON invalide, erreur 500 de llama.cpp.
    Trois garde-fous ajoutés (TDD) : réécriture complète d'un fichier
    existant de plus de 60 lignes refusée ; réponse coupée non fatale
    (modèle prévenu, 3 fois) ; après une coupure, `write_file` retiré des
    outils. **Aucun n'a suffi** : à température 0 le modèle reproduit la
    même réponse coupée au caractère près. Conclusion assumée, sans
    empiler davantage de consignes : **la mécanique est prête, le
    développement autonome demande un modèle de code et un grand
    contexte** — la machine dédiée (cf. jalons 26-27). Ticket de test
    annulé : copie de travail et branche effectivement supprimées.
  - Testé : `workspace` (vrai git : branche isolée, idempotence, diff,
    commit hors de main, suppression, identifiants refusés ; `Checker` :
    succès/échec, environnement vidé, gofmt/vet/build, délai), `agent`
    (outils d'écriture et interdits, `edit_file` exact/introuvable/ambigu,
    motifs de paquet, développeur : écrit/teste/termine, prompt, copie de
    travail, limite, réécriture refusée, coupure récupérée/retrait de
    `write_file`), `tickets` (développement, vérification refaite,
    seconde tentative, diff vide, erreur de l'agent, revue, transitions,
    sans développeur), `cmd/jarvisapp` (diff échappé et coloré, rapport,
    accepter/changements, relance). Suite complète verte (`-race
    -tags=integration`).
  - **Aussi corrigé pendant ce jalon** : le lanceur ne démarrait plus
    depuis le Finder/Dock (PATH minimal sans Homebrew ni Go : ni
    `llama-server`, ni `go`, ni `soffice` trouvés) — `WithToolPaths`,
    testé, commit séparé.

- **Correctifs du harnais de l'agent (ticket réel "Ajouter commentaire sur
  document") : faits.** Le ticket de l'utilisateur échouait en
  développement. Diagnostic : plan déjà faux (fichiers sans rapport ; la
  vraie cible est `webapp.Job`, son store, la recherche et la vue détail),
  puis 40 étapes à chercher des identifiants inventés sans rien modifier ;
  la relance rejouait le même déroulé (température 0). Ticket trop gros
  pour Qwen3-8B à 8k de contexte — mais cinq défauts du harnais trouvés et
  corrigés (TDD, commit bfb701a) : stagnation détectée (recadrage après 6
  appels stériles d'affilée, arrêt à 12 — un échec rapide et expliqué
  plutôt que 40 étapes), température 0,5 à partir de la deuxième tentative,
  vérification "aucun changement" avant la vérification complète (plus de
  minutes de tests sur une copie intacte), délai et messages d'erreur.
  - **Bug trouvé en relançant ce même ticket, corrigé** : l'agent n'avait
    rien modifié, mais le ticket est passé en "diff à valider" avec un faux
    diff — `workspace.Diff` comparait la copie à la **pointe** de main, qui
    avait avancé depuis la création de la copie (commit bfb701a) : ces
    commits apparaissaient à l'envers, le contrôle "diff vide" ne voyait
    rien, et le résumé de l'agent ("champ Commentaire ajouté") était
    invraisemblable sans que rien ne le contredise. Diff désormais calculé
    depuis la **base commune** (`git merge-base`) ; une copie reprise sans
    travail propre est ramenée au main actuel (avance rapide seulement),
    sinon l'agent développerait sur du code périmé. Testé sur un vrai dépôt
    (main qui avance après la création de la copie). Accepter un diff ne
    fait encore que changer le statut (le déploiement est un jalon à
    venir) : main n'a jamais été touché.
- **Jalon 29 — page Architecture (choix techniques, jalons, commits,
  infrastructure en temps réel) : fait, en attente de validation
  utilisateur.** Demandé : "une page où je vois tous les choix techniques
  qu'on a faits, les différents commits avec l'explication, un schéma de
  l'infrastructure ; cette information devra être mise à jour en temps
  réel". Le déploiement des tickets, prévu au jalon 29, devient le jalon 30.
  - **Aucune donnée recopiée** : tout est relu à chaque affichage depuis
    les sources — CLAUDE.md (décisions, contraintes, jalons), git
    (commits, message complet, diff ; travail non commité) et les
    composants eux-mêmes (sondés). Tenir CLAUDE.md et les messages de
    commit à jour suffit à tenir la page à jour.
  - **`internal/projectinfo`** (nouveau, bibliothèque standard + `git`) :
    `Commits` (historique, jalon cité en tête du sujet), `Show` (diff d'un
    commit — le hash vient de l'URL : **hexadécimal uniquement**, jamais
    une révision ni une option, `--end-of-options`), `WorkingChanges`,
    `Fingerprint` (commit courant + fichiers modifiés et leur date +
    CLAUDE.md) ; `ParseProjectDoc` (sections `##`, jalons de "État des
    jalons" avec numéro/titre/statut, titres sur plusieurs lignes, sous-
    sections `###` en référence ; tolérant par construction, garde-fou sur
    le vrai CLAUDE.md) ; `RenderMarkdown` (le sous-ensemble utilisé ici,
    **tout échappé**) ; sondes (`LlamaCheck` : `/health` puis modèle servi ;
    `BinaryCheck`, `DirCheck`, `FuncCheck`), `Diagram.Probe` (en parallèle,
    délai commun) et `RenderSVG` (grille, liens verticaux entre rangées aux
    arrivées réparties, couleurs par classes CSS du thème).
  - **Temps réel sans tout redessiner** : la page sonde toutes les 4 s une
    empreinte (`/architecture/version`) — 204 si rien n'a changé, sinon
    `HX-Refresh` ; l'onglet courant survit au rechargement (ancre d'URL).
    Un commit, une modification de fichier ou de CLAUDE.md apparaît donc en
    quelques secondes, sans perdre sa place le reste du temps. Le schéma
    d'infrastructure se re-sonde toutes les 5 s.
  - **UI** (onglet Architecture) : **Infrastructure** (schéma SVG : entrées,
    application, traitements, modèles, stockage — état et détail réels de
    chaque composant : modèle servi, latence Atlas, documents en file,
    outils trouvés — et tableau), **Choix techniques** (décisions
    tranchées/en attente, contraintes, architecture, non-goals... avec
    sommaire ; setup et corpus en référence), **Jalons** (du plus récent,
    statut, détail, commits associés ; travail non commité en tête),
    **Commits** (message complet, diff coloré chargé à l'ouverture).
  - Deux titres de CLAUDE.md coupés sur deux lignes remis sur une (ils
    s'affichaient tronqués).
  - Testé : `projectinfo` (vrai dépôt git temporaire ; découpage d'un
    CLAUDE.md d'exemple et du vrai ; Markdown : listes imbriquées,
    continuations, code protégé, gras autour du code, échappement ; sondes
    contre `httptest` ; délai et parallélisme ; SVG), `cmd/jarvisapp`
    (page : décisions, jalons, commits, échappement ; empreinte inchangée
    puis changée ; diff d'un commit, révision non-hash refusée ; schéma
    sondé ; onglet de nav). Validation visuelle : binaire sur :8091
    (collections de test), captures des quatre onglets — deux défauts
    trouvés ainsi et corrigés (liens entre rangées qui s'entassaient sur le
    flanc d'un nœud ; gras contenant du code non rendu).

- **Jalon 30 — déploiement des tickets (fusion vérifiée, redémarrage,
  retour arrière) : fait, validé en conditions réelles, en attente de
  validation utilisateur.** Dernière étape du cycle "l'application
  s'auto-écrit" : accepter le diff (seconde validation humaine) déploie.
  - **main ne bouge qu'une fois tout vérifié** (`internal/deploy`,
    `Deployer.Deploy`) : dépôt principal sans travail suivi non commité
    (sinon refus explicite, fichiers nommés) → la branche du ticket intègre
    le main actuel (conflit : fusion annulée, fichiers nommés) →
    vérification complète (templ, gofmt, vet, build, tous les tests) →
    compilation d'un nouveau binaire à côté de l'ancien → **essai à blanc**
    (la nouvelle version démarre sur un port libre, collections jetables
    `*_deploycheck`, sans dossier surveillé, copie locale ni marqueur ; `/`,
    `/documents`, `/tickets`, `/architecture` doivent répondre 200 ; un
    arrêt au démarrage est vu aussitôt, sortie jointe) → **main avance par
    avance rapide seulement** → ancien binaire gardé en `.prev`, marqueur
    `~/.jarvis/deploy.json` écrit → le processus **se remplace** par la
    nouvelle version (`syscall.Exec` : même PID, le lanceur continue de le
    surveiller). Tout échec avant l'avance de main laisse main, binaire et
    marqueur intacts ; un échec après (échange de binaire, redémarrage) est
    défait sur place.
  - **Attendre le calme** : un redémarrage couperait un document en
    traitement ou un autre ticket — le déploiement attend (et le dit dans
    le fil), puis prend la file des modèles. Limite connue : un document
    importé dans la seconde qui précède le redémarrage est marqué
    interrompu (à relancer), comme après tout redémarrage.
  - **Confirmation et retour arrière** : la nouvelle version, une fois à
    l'écoute, lit le marqueur et **confirme** (ticket "Déployé", copie de
    travail et branche supprimées) — avant la reprise des tickets
    orphelins. Un déploiement interrompu au redémarrage est distingué par
    `Ticket.DeployStartedAt` (écriture ciblée `Store.SetDeployStarted`,
    posée juste avant `Deployer.Deploy`, effacée à chaque lancement) :
    commencé, il revient en revue (« vérifie main ») ; s'il n'avait fait
    qu'attendre le calme, il est **repris automatiquement**, avec ou sans
    pilote automatique, un ticket à la fois du plus ancien au plus récent
    — il réintègre le main qui a avancé et refait vérification et essai à
    blanc. Si elle s'arrête avant, **le lanceur** (qui surveille le
    PID) rétablit l'ancien binaire (la version fautive gardée en
    `.failed`), note la raison (code de sortie + fin du journal) et le
    relance ; l'ancienne version, au démarrage, **ramène main à l'état
    d'avant par un commit de retour arrière** (`git commit-tree` de
    l'arbre précédent : pas de réécriture d'historique ; main laissé tel
    quel, avec un avertissement, si quelqu'un l'a bougé entre-temps) et
    renvoie le ticket en revue avec la raison. Une seule fois par
    déploiement. Sans lanceur (application lancée à la main), pas de
    retour arrière automatique : l'essai à blanc reste le filet principal.
  - **Push vers GitHub : bouton du ticket déployé** (demandé ensuite par
    l'utilisateur ; **automatique depuis le 29/12/2026**, voir « Tickets sans
    relecture » — le bouton ne sert plus qu'après un échec). Le volet
    liste les commits de main pas encore sur GitHub (selon la dernière
    connaissance locale d'`origin/main`) : **tout main part**, pas seulement
    le ticket, et la confirmation le dit. `workspace.Manager.Push` : depuis
    main uniquement, **jamais de push forcé** (GitHub en avance : refus qui
    explique quoi faire), délai de 2 min, **aucune invite** (toutes les
    commandes git de Jarvis tournent avec `GIT_TERMINAL_PROMPT=0` : sans
    terminal, une invite bloquerait sans fin) — identifiants du trousseau
    macOS (remote HTTPS + osxkeychain, vérifié sans invite par un
    `push --dry-run`). Un échec est consigné dans le fil, le ticket reste
    déployé, le push se retente. `Ticket.Pushed` persisté. Sans source
    d'information sur GitHub, le volet ne prétend pas que main est à jour
    (régression attrapée par un test existant). Validé en réel dans le
    clone, `origin` pointé sur un dépôt nu local (rien envoyé au vrai
    GitHub) : ticket déployé, 2 commits listés, push, dépôt distant à jour.
  - `internal/workspace` : `SyncWithBase`, `BaseClean`, `BaseHead`,
    `Promote` (avance rapide, dépôt principal forcément sur main),
    `RestoreBase`. Piège trouvé par les tests : `TrimSpace` sur la sortie
    de `git status --porcelain` mange la première colonne (" M a.go").
  - `internal/tickets` : étapes `deploiement` et `deploye` (un déploiement
    n'est jamais annulé en plein vol : il se confirme ou revient en revue),
    `StartDeployment` (un ticket accepté avant ce jalon), `Busy`,
    `ConfirmDeployment`, `DeploymentRolledBack`, reprise d'un déploiement
    interrompu. UI : "🚀 Accepter et déployer" (avec confirmation), suivi en
    direct, rappel `git push`. Flags `--deploy` (défaut vrai, avec
    `--agent-dev`), `--deploy-marker`.
  - **Validé en conditions réelles, isolé de l'application et du dépôt de
    l'utilisateur** : clone du dépôt, HOME factice (config du lanceur et
    marqueur à part), le vrai lanceur, les vrais modèles, collections de
    test, port 8091. (1) Ticket changeant le titre de la page Architecture,
    main ayant avancé pendant la revue : intégration de main, vérification,
    essai à blanc, avance de main, redémarrage **sous le même PID**, nouveau
    titre en ligne, ticket "Déployé" — **27 s**. (2) Ticket qui passe tests
    et essai à blanc mais s'arrête sur le vrai port : le lanceur rétablit
    l'ancienne version en 2 s, main revient à l'arbre d'avant par un commit
    de retour arrière, le ticket repart en revue avec le message d'arrêt.
  - **Bug trouvé par ce déploiement réel, corrigé** : le premier essai du
    ticket (2) a été **refusé à juste titre** — un test intermittent,
    `TestJobManager_Submit_MaterializesContentForRunner`, échouait sous
    charge : `JobManager` enregistrait le job terminé *avant* de supprimer
    son fichier temporaire (`defer`). Fichier désormais supprimé avant la
    fin enregistrée ; test passé 30 fois sur 30.
  - Testé : `deploy` (marqueur atomique, retour arrière du binaire une
    seule fois, réécriture des options, essai à blanc contre un vrai
    processus — pages, page en erreur, arrêt immédiat —, déployeur : ordre
    des étapes, six échecs sans rien toucher, rapport de test dans
    l'erreur, redémarrage raté entièrement défait), `workspace` (vrai git :
    intégration puis avance, conflit annulé, refus, retour arrière),
    `tickets` (déploiement, échec, attente du calme, confirmation, retour
    arrière, reprise, transitions, déploiement d'un ticket accepté — ce
    dernier test écrit en même temps que son code, pas vu rouge d'abord),
    `cmd/jarvisapp` (règlement du marqueur au démarrage : confirmation,
    retour arrière, main bougé, erreur ; volet et routes). Suite complète
    verte (`-race`).
- **Ticket "Ajouter commentaire sur document" : faux déploiement analysé,
  garde-fous ajoutés, fonctionnalité livrée à la main.**
  - **Ce qui s'était passé** : Qwen3-8B n'a rien écrit en trois
    tentatives (recherches d'identifiants inventés). La 3e tentative a
    tourné dans une copie restée sur un main antérieur à `bfb701a` : le
    diff, alors calculé contre la pointe de main, montrait ces commits à
    l'envers (déjà corrigé par `bc358d2`, base commune). Le résumé de
    l'agent (« champ ajouté, tests écrits ») était faux. Au déploiement,
    la branche intégrant main est devenue identique à main : « main avance
    2f6a18f → 2f6a18f », ticket « Déployé » sans rien livrer.
  - **Garde-fous** : `deploy.Deployer` refuse, juste après l'intégration
    de main, une branche qui n'apporte aucune modification (« rien à
    déployer ») ; `tickets.Manager.develop` renvoie à l'agent un diff qui
    modifie du Go sans aucun `_test.go` (TDD strict ; `_templ.go` générés
    exclus), puis échoue s'il persiste.
  - **Fonctionnalité** : `webapp.Job.Comment`, `JobManager.SetComment`
    (préservé pendant un traitement, comme les tags), recherche sur
    `comment` (Fake et Mongo), `MongoStore.MigrateComments` lancée à chaque
    démarrage (commentaire vide là où le champ manque, idempotente — critère
    d'acceptation), zone de commentaire sous le titre de la fiche d'un
    document traité (pas pendant le traitement : la fiche se rafraîchit et
    effacerait la saisie), `POST /documents/{id}/comment` (HTMX).
  - Validé en réel sur une instance séparée (:8091, `jobs_test`) :
    migration d'un document sans champ, enregistrement, recherche,
    rechargement. Tests Mongo d'intégration verts.
- **Jalon 31 — onglet Agents : les agents du système et leurs prompts,
  modifiables depuis l'interface.**
  - `internal/agents` : `Definition` (nom, famille, rôle, modèle, outils,
    prompt par défaut, repères obligatoires, ce que le code ajoute),
    `Defaults` pour les quatre agents — classification, extraction
    (famille Documents), analyse de ticket, développement (Tickets) ; les
    prompts par défaut restent dans leurs paquets, testés avec leur code,
    et les outils sont lus dans `agent.ReadOnlySpecs`/`DevSpecs`.
  - `Registry` : prompt en vigueur en mémoire (lu à chaque appel, pas
    d'aller-retour MongoDB par page extraite), écrit dans le `Store` avant
    d'être appliqué (rien ne change si l'écriture échoue), historique des
    versions remplacées (20 au plus), rétablissement du défaut.
    Validation : non vide, repères obligatoires présents, aucun repère
    inconnu. `MongoStore` : collection `agents` (`--agents-collection`),
    un document par agent.
  - **Repères nommés au lieu de `%s`** : `{{types}}` (classification),
    `{{type_document}}` (extraction). Avec `fmt`, un « 100 % » écrit dans
    un prompt modifié produisait `%!)(string=...` — vu rouge dans le test.
  - Branchement : `classify.LLMClassifier.Prompt`,
    `pipeline.Pipeline.ExtractionPrompt` (relu par document),
    `agent.Analyzer/Developer.Instructions` (le contexte du projet et
    `/no_think` restent ajoutés par le code). Consignes par défaut
    exportées : `agent.DefaultAnalysisPrompt`, `DefaultDevelopmentPrompt`.
  - Interface : onglet Agents (cartes groupées : rôle, modèle, outils, état
    du prompt), fiche d'un agent (éditeur, repères, refus expliqué sans
    perdre la saisie, rétablir, historique).
  - Validé en réel sur une instance séparée (:8091, collections de test,
    vrais modèles) : prompt d'extraction modifié dans l'interface, facture
    classée puis extraite, le prompt conservé dans le résultat est bien le
    nouveau. `agents.MongoStore` testé contre Atlas (test écrit en même
    temps que son code, pas vu rouge d'abord).
- **Ticket "Ajouter un filtre sur les documents" : échec analysé, trois
  défauts du harnais corrigés, filtre livré à la main.**
  - **Ce qui s'était passé** : l'analyse a cherché
    `Document|Filter|date|...` ; 1019 correspondances, dont l'agent n'a vu
    que 8 lignes (60 résultats, puis sortie coupée à 3000 caractères,
    ordre alphabétique : `Makefile`, `cmd/jarvis/...`). Plan bâti sur
    `internal/store` (le stockage sur disque de la CLI) au lieu de
    `cmd/jarvisapp` + `internal/webapp`. Développement : tentative 1 sans
    modification (bien détecté) ; tentative 2, Qwen3-8B boucle dans un
    `write_file` (la même ligne de commentaire répétée) jusqu'à des
    arguments JSON coupés — **renvoyés tels quels dans l'historique**,
    llama.cpp les relit et répond 500 à chaque requête suivante : les
    trois « relances » ont échoué dans la même seconde.
  - **Correctifs (TDD)** : historique assaini (arguments invalides → `{}`,
    l'erreur de l'outil reste visible du modèle) ; recherche : au-delà de
    ce qui tient dans la sortie, **résumé par fichier trié par nombre de
    correspondances**, fichiers générés (`_templ.go`) et minifiés ignorés ;
    **carte du code** (`agent.PackageMap` : chaque paquet et la première
    phrase de son commentaire, tous les paquets gardés en raccourcissant
    les descriptions, mentions de jalon retirées) donnée aux agents
    d'analyse et de développement — extrait de CLAUDE.md ramené de 4000 à
    2500 caractères pour laisser la place à la conversation.
  - **Fonctionnalité** : filtre par **date d'import** (la seule date que
    tous les documents ont ; les dates métier sont des champs extraits,
    propres à chaque type). `ListQuery.CreatedFrom/CreatedBefore`
    (intervalle semi-ouvert, Fake et Mongo `created_at`), champs « Importé
    du / au » (bornes incluses, heure locale) combinés à la recherche et au
    type, bouton Effacer, date invalide ou inversée expliquée. Au passage :
    les liens de filtre par type n'échappaient pas la recherche (un « & »
    la coupait) — reconstruits avec `url.Values`, et gardent les dates.
  - Validé : Mongo réel (Atlas), capture de la page sur une instance
    séparée (:8091). Constat hors périmètre : en largeur étroite, la barre
    de navigation (qui ne passe pas à la ligne) élargit toute la page.
- **Ticket "Déplacer le filtre date documents" : échec dû à l'environnement,
  pas au modèle — ticket gardé tel quel en exemple (non développé).**
  - **Constat** : `list_files internal/webapp` → `operation not
    permitted` ; toutes les recherches → « (aucun résultat) », même sur
    « document ». Le processus Jarvis en service ne pouvait plus lire son
    propre dépôt : la page Architecture affichait aussi `open CLAUDE.md:
    operation not permitted` et `git: Unable to read current working
    directory`. Au démarrage (19:04) l'analyse du code avait pourtant lu le
    dépôt : l'accès a été retiré ensuite. Signature typique d'un refus de
    macOS sur un dossier protégé (le dépôt est dans `~/Documents` ;
    `Jarvis.app` est signé ad hoc, identifiant `a.out`) — non prouvé
    d'ici : journaux et base des autorisations illisibles depuis le
    terminal.
  - **Défauts du harnais qui ont transformé ce refus en « tourne en
    rond »** (corrigés, TDD, refus simulé par un dossier `chmod 000` :
    même `fs.ErrPermission`) : la recherche ignorait un dossier illisible
    et répondait « (aucun résultat) » — elle renvoie désormais une
    `ERREUR D'ACCÈS` (racine illisible) ou signale les chemins illisibles
    (recherche incomplète) ; `list_files`/`read_file` distinguent l'accès
    refusé ; l'agent s'arrête **dès la première erreur d'accès** et
    **vérifie l'accès au dépôt avant d'appeler le modèle**, avec un message
    qui désigne l'accès (et où le rétablir) au lieu d'accuser le ticket.
  - **Suite retenue par l'utilisateur : `Jarvis.app` signé avec une
    identité stable.** `make signing-identity` (une fois,
    `scripts/signing_identity.sh`) : certificat auto-signé de signature
    de code, trousseau dédié `~/.jarvis/signing/` (mot de passe aléatoire
    à côté, 0600 ; ajouté à la liste de recherche des trousseaux, sans
    quoi codesign ne trouve pas l'identité). `make package-app` signe
    (`scripts/sign_app.sh`) : l'exigence désignée devient `identifier
    "com.julianandrieux.jarvis.launcher" and certificate leaf = H"..."`,
    **identique d'une compilation à l'autre** (vérifié : deux binaires
    différents, même exigence) — l'autorisation macOS n'est plus liée à
    l'empreinte du binaire. Sans identité : signature ad hoc et
    avertissement.
  - **Constat en chemin : iCloud Drive synchronise `~/Documents`**
    (option « Bureau et Documents »), donc le dépôt. Son fournisseur de
    fichiers pose des attributs étendus (`FinderInfo`, `fileprovider`)
    quelques secondes après chaque écriture, et macOS pose
    `com.apple.macl` (non retirable) sur le binaire : codesign refusait
    par intermittence (« detritus not allowed »). Copie sans attributs
    (`cp -X`), signature dans un dossier temporaire hors d'iCloud puis
    recopie (`ditto --noextattr`), vérification non stricte (iCloud
    repose `FinderInfo` sur le bundle ensuite ; la signature reste
    valide). Un dépôt git synchronisé par iCloud reste fragile en soi
    (conflits, fichiers évincés) : à garder en tête.
- **Jalon 32 — notes et tâches (prototype) : fait, en attente de validation
  utilisateur.** Demandé : "me servir de cette application pour ma prise de
  note et pour la création de ma todo". Décisions de l'utilisateur :
  stockage Atlas (cf. contraintes, exception 3) ; périmètre : notes
  Markdown, todo à échéances, liens notes ↔ tâches, liens vers les
  documents.
  - **`internal/notes`** (nouveau) : `Note` (titre, Markdown, tags,
    épinglée, documents liés) et `Task` (échéance **"AAAA-MM-JJ" — une
    date, pas un instant** : ni fuseau ni heure, l'ordre alphabétique est
    l'ordre chronologique ; priorité ; note et document liés).
    `ParseQuickAdd` : mots-clés **en fin de saisie** seulement
    (aujourd'hui, demain, après-demain, jour de la semaine — jamais
    aujourd'hui —, JJ/MM — l'an prochain si passée —, JJ/MM/AAAA, « ! »,
    « !basse ») ; dates impossibles (31/02) refusées au lieu d'être
    normalisées par `time.Date`. `GroupTasks` (En retard, Aujourd'hui, À
    venir, Sans échéance, Terminées ; priorité puis échéance puis
    ancienneté). `DueLabel` (aujourd'hui, demain, hier, jour de la
    semaine, JJ/MM) — **arrondi du nombre de jours** : une journée de
    changement d'heure dure 23 h (vu rouge sur le 29 mars avec une
    troncature). `Service` (création, enregistrement, liens, saisie
    rapide, cocher, validation de l'échéance ; supprimer une note garde
    ses tâches, déliées). **Un seul contrat de test pour `FakeStore` et
    `MongoStore`** (le faux ne peut plus diverger du vrai, cf. jalon 23) ;
    recherche Mongo **littérale** (`regexp.QuoteMeta`).
  - **UI** : onglets **Notes** (cartes, épinglées d'abord, recherche,
    filtres par tag ; note en lecture — Markdown rendu par
    `projectinfo.RenderMarkdown`, tout échappé — ou en édition ; ses
    tâches, saisie rapide ; documents liés, lier/délier) et **Tâches**
    (saisie rapide, groupes, cocher, fiche d'édition avec refus expliqué
    sans perdre la saisie). La fiche d'un document charge ses notes et
    tâches liées sous les onglets (« + Note sur ce document », saisie
    rapide). Retour après une action : chemin local seulement (pas de
    redirection ouverte). Flags `--notes-collection`, `--tasks-collection`.
  - Validé : contrat Mongo sur Atlas ; instance séparée (:8091,
    collections jetables) — note épinglée liée à un document, tâches par
    saisie rapide, captures des quatre écrans ; deux défauts vus ainsi et
    corrigés (étiquette qui renvoyait à la note/au document où l'on est
    déjà ; bloc repoussant les onglets du document). `MongoStore` écrit en
    même temps que son test (pas vu rouge d'abord).
- **Jalon 33 — deux espaces : l'application (claire) et l'Admin (sombre) :
  fait, en attente de validation utilisateur.** Demandé : "une partie avec
  un layout light et très user friendly avec Importer, Documents, Notes,
  Tâches et Tickets et une partie Admin en mode dark avec le reste".
  - **Adresses** : l'Admin vit sous `/admin` (`/admin/agents`,
    `/admin/architecture`, `/admin/classes`, `/admin/model`,
    `/admin/tests`, `POST /admin/tests/run`, `POST /admin/refresh`) ;
    `/admin` mène à l'Architecture. Les anciennes adresses (favoris)
    **redirigent en 301, paramètres compris**. Un préfixe unique permettra
    de protéger l'Admin plus tard. L'essai à blanc du déploiement visite
    désormais `/admin/architecture`.
  - **Thèmes** : `Layout` déduit l'espace de l'onglet actif (aucune
    signature changée) et pose `theme-user` ou `theme-admin` sur `<html>`.
    L'application est **toujours claire**, l'Admin **toujours sombre** —
    le thème ne suit plus le réglage du système (le bloc
    `prefers-color-scheme` devient `html.theme-admin`). Application : fond
    plus doux, rayons plus grands, onglets en pastille avec icônes,
    boutons plus grands ; lien discret « ⚙ Admin ». Admin : badge ADMIN,
    lien « ← Application ».
  - Testé : chaque page de chaque espace (thème, navigation propre, lien
    vers l'autre espace), accueil `/admin`, redirections des anciennes
    adresses ; captures des deux espaces sur une instance séparée — un
    défaut vu ainsi et corrigé (la case à cocher des tâches héritait du
    rembourrage des boutons de l'espace utilisateur).
- **Jalon 34 — barre latérale de l'application : fait, en attente de
  validation utilisateur.** Demandé : "une side bar sur le côté où j'aurais
  les todo avec une échéance dans la semaine, les jobs en cours, les
  erreurs à suivre".
  - **Contenu** (`buildSidebar`, fonction pure testée) : **Cette semaine**
    — tâches non faites, en retard (incluses : c'est quand elles sont le
    plus urgentes) ou à échéance dans les 7 jours, dans l'ordre de la todo,
    8 au plus puis « + N » ; **En cours** — documents en traitement ou en
    attente, tickets en analyse/développement/déploiement, tickets qui
    attendent une validation (plan ou diff) ; **Erreurs à suivre** —
    documents et tickets en échec (première ligne de l'erreur, message
    complet au survol : la cause est souvent à la fin).
  - **Affichage** : à droite de toutes les pages de l'application (pas de
    l'Admin), chargée à part (`GET /sidebar`) et **rafraîchie toutes les
    15 s** ; cocher une tâche depuis la barre ne recharge que la barre
    (`POST /sidebar/tasks/{id}/toggle`) ; bouton ☰ pour la replier
    (préférence du navigateur, `localStorage`) ; masquée sous 1000 px de
    large. Une source illisible laisse son bloc vide plutôt que de casser
    la barre.
  - Validé sur une instance séparée : tâches de la semaine (retard,
    aujourd'hui, priorité), un `.docx` corrompu vu « En cours » puis dans
    « Erreurs à suivre » ; captures de la page Tâches et d'une fiche de
    document (deux volets + barre). Deux tests (cocher depuis la barre,
    rendu du fragment) écrits en même temps que leur code.
  - **Constat hors périmètre, corrigé ensuite (jalon 35)** : quand la conversion d'un
    fichier échoue, le volet d'aperçu de sa fiche affiche un brut « 404
    page not found » (pas de version PDF).
- **Jalon 35 — l'agent de développement, rendu utilisable sur un vrai
  ticket (ticket d'exemple "Déplacer le filtre date documents", rejoué
  dans un clone isolé) : harnais corrigé, développement réel pas encore
  abouti.** Demandé : "il faut qu'on arrive à faire fonctionner l'agent qui
  développe les tickets". Chaque correctif vient d'une étape réelle
  observée (TDD, reproduit d'abord en test).
  - **Analyse** : la carte du code **nomme les pages** d'un dossier de
    gabarits (`documents`, `notes`, `tasks`…) — l'analyse partait dans
    `internal/webapp` ; ensuite droite sur `documents.templ` en 4 étapes.
    **Plan vérifié** : un chemin cité qui n'existe pas (vu :
    `internal/webapp/list_jobs.go`) renvoie le plan au modèle, 2 fois au
    plus (« (nouveau) » pour un fichier à créer).
  - **Développement** : `edit_file` **tolère l'indentation** (espaces pour
    tabulations, numéros de ligne de read_file recopiés), toujours à un
    seul endroit, le nouveau texte remis à l'indentation du fichier ;
    **modification sans effet = erreur** (vu : « Modifié » alors que rien
    n'avait changé) ; lignes proches **par mots-clés** si l'extrait est
    reformulé. **`read_file` tient dans le budget de sortie** (vu : 250
    lignes coupées à 3000 caractères, le modèle ne voyait que ~60 lignes
    sans le savoir) et dit la plage affichée et la suite ; une recherche
    dans un fichier rappelle `start_line`/`end_line`. Le garde-fou de
    répétition ne bloque plus que les **appels stériles** (vu : relecture
    refusée alors que la compaction disait « relis ») et se réinitialise
    après une écriture. En développement, **une réponse en texte ne
    termine plus** la tentative. « Aucun fichier modifié » **relance**
    l'agent avec une consigne au lieu d'échouer. `run_tests cmd/x`
    complété en `./cmd/x`. **Extraits du code dans la consigne** : les
    lignes des fichiers du plan qui contiennent les mots du ticket (vu : le
    modèle ne lisait jamais le formulaire) — recherche de mots, pas
    d'index. **`--agent-max-tokens` (2048)** : sans limite, une réécriture
    complète qui s'emballe générait 6 min puis saturait le contexte (et
    continuait côté serveur après l'arrêt du client) ; un `write_file` aux
    arguments tronqués compte comme une coupure (`write_file` retiré,
    consigne d'utiliser `edit_file`).
  - **Résultat en réel (Qwen3-8B, 8k de contexte)** : analyse juste et
    rapide ; en développement, le modèle trouve et lit le formulaire, un
    `edit_file` réussit une fois (retrouvé malgré l'indentation) — mais il
    persiste à vouloir réécrire le fichier entier (536 lignes) au lieu de
    l'éditer. Le dernier essai (avec la limite de jetons) n'a pas pu
    aboutir : **machine saturée** (17,2 Go de swap sur 18, charge 42 —
    modèles + applications + tâches de fond de macOS), chaque étape prenant
    plusieurs minutes. À rejouer machine reposée ; le constat de fond du
    jalon 28 tient : un modèle de code et un plus grand contexte (machine
    dédiée) restent la vraie réponse.
  - **Aussi** : fiche d'un document dont la conversion a échoué — message
    et téléchargement de l'original au lieu d'une iframe vers un PDF
    absent ; les adresses d'aperçu sans fichier répondent une page lisible
    (`webapp.ConversionFailed`, préfixe d'erreur défini à un seul
    endroit).
- **Essai de modèles de code sur le Mac (après le jalon 35) : fait,
  Devstral Small 2 retenu.** Décision de
  l'utilisateur : essais sur le Mac, "pas besoin de vitesse, juste de
  résultat". Candidats argumentés (scores publiés par les éditeurs) :
  **Qwen3.6-27B** (dense, SWE-bench Verified 77,2, Apache 2.0, 262k de
  contexte, Q4_K_M 16,8 Go) et **Devstral Small 2 24B** (68,0, Apache 2.0
  — licence vérifiée sur la fiche officielle de Mistral, 256k, Q4_K_M
  14,3 Go) ; poids dans `~/models`. Réglages d'agent ajoutés :
  `--agent-tool-output-chars`, `--agent-thinking`, `--agent-temperature`.
  - **Mémoire** : macOS laisse ~17,8 Go au GPU (M3, 24 Go). Qwen3.6-27B ne
    tient qu'avec 8k de contexte (16k et 32k : « Insufficient Memory »,
    même avec `--fit`, `-ngl 40`, `-ub 256` ou un cache en 8 bits) — pas
    un vrai test. **Devstral tient avec 32k** (cache 8 bits, 5,9 jetons/s).
    Pièges : `-np` par défaut crée 4 emplacements de 32k ; « modèle prêt »
    (`/health`) ne garantit pas que le calcul passe — une vraie requête de
    contrôle s'impose. Les modèles de documents (~12 Go) sont arrêtés
    pendant un essai.
  - **Devstral, ticket d'exemple, bout en bout** : analyse 10 min (plan
    juste), développement 11 min en 12 étapes (une seule modification) —
    **premier diff réussi de l'agent**. Mais les champs de date sont sortis
    du `<form>` (plus envoyés), tous les tests passant ; après « Demander
    des changements », corrigé en 6 min 30 — sauf que la capture montre
    les dates **à droite**, pas en dessous. Test de garde ajouté
    (`TestDocuments_DateFieldsAreInsideTheSearchForm`, échoue sur le 1er
    diff).
- **Jalon 36 — relecture des diffs par un agent : mécanisme fait ; le
  relecteur Devstral s'est révélé non fiable sur le cas réel.** Demandé :
  "un agent qui relit et évalue la qualité du code produit selon des
  standards qu'on définit".
  - `agent.Reviewer` (lecture seule, fin par `submit_review` : verdict
    `acceptable`/`a_reprendre`, résumé, remarques fichier/ligne/gravité ;
    verdict mal formé renvoyé au modèle ; une remarque « bloquant »
    empêche l'acceptation). Standards = son prompt, agent « Relecture de
    code » de l'onglet Agents (`agent.DefaultReviewPrompt` tiré de
    CLAUDE.md et de l'essai). `tickets.Manager` : après vérification
    finale et contrôle TDD, relecture ; « à reprendre » relance le
    développeur avec les remarques (`MaxReviewRounds`, 2 ; sans consommer
    ses tentatives) ; ensuite, ou si la relecture échoue, le diff va
    **toujours** à la revue humaine, verdict et remarques affichés avant
    le diff (`Ticket.Review`, persisté). `--agent-review` (défaut vrai),
    même modèle à température 0. Le relecteur ne reçoit que les fichiers
    écrits à la main (vu : les `_templ.go` générés noyaient le vrai
    changement).
  - **Essai réel (Devstral développeur et relecteur)** : le développeur a
    ajouté cette fois un style `.date-filters`, mais a de nouveau sorti
    les champs du `<form>` ; **le relecteur a conclu « acceptable »**.
    Rejoué seul sur le diff propre, avec les standards par défaut puis
    avec une consigne imposant de citer les lignes du `<form>` : il lit
    bien ces lignes et affirme à tort que les champs y sont. Un modèle
    qui relit ses propres diffs partage ses angles morts. Pistes : un
    relecteur plus fort (Qwen3.6-27B, limite GPU à relever), des
    **normes vérifiées par des tests** pour les défauts récurrents (cf.
    jalon 9 ; le test de garde ci-dessus l'aurait arrêté), une relecture
    visuelle (capture + modèle de vision).
- **Jalon 37 — bascule des modèles par profil : fait, en attente de
  validation utilisateur.** Les modèles de documents (VLM + Qwen3-8B,
  ~12 Go) et Devstral (~16 Go) ne tiennent pas ensemble sur le Mac :
  Jarvis charge le bon profil selon le travail.
  - `internal/models` (nouveau) : `Switcher.Use(profil)` arrête d'abord les
    serveurs des autres profils (la mémoire ne tient pas les deux), démarre
    ceux du profil qui ne répondent pas, attend `/health` ; déjà chargé :
    rien ; serveur mort : relancé ; serveur commun à deux profils : gardé.
    `ProcessRunner` : `llama-server` détaché (son propre groupe : il survit
    à un redémarrage de jarvisapp), arrêt par le port (`lsof`, SIGTERM puis
    SIGKILL) — un serveur lancé à la main est géré pareil. Testé avec de
    vrais processus (le binaire de test joue un faux serveur).
  - `gate.Gate.AcquireFor(profil)` : la bascule a lieu pendant qu'on détient
    la file, donc jamais pendant un autre traitement. Documents →
    « documents » ; analyse et développement des tickets → « code » ; une
    bascule impossible fait échouer avec la raison. `Acquire()` (attente du
    calme avant un déploiement) ne bascule pas.
  - **Lanceur** : `code_model_path` (+ `code_mmproj_path`, `code_model`,
    `code_port`) dans `launcher.json` → il écrit les profils dans
    `~/.jarvis/models.json`, **ne démarre plus lui-même les serveurs de
    modèles** (sinon il prendrait l'arrêt d'un serveur lors d'une bascule
    pour une panne et fermerait tout) et passe à jarvisapp `--models-file`
    et les réglages de l'agent mesurés sur Devstral (32k de contexte,
    sorties d'outils 12000, 12288 jetons, température 0,15). Sans modèle de
    code : comportement d'avant. jarvisapp charge « documents » au
    démarrage (dans la file) ; l'essai à blanc d'un déploiement ne gère
    jamais les modèles (`--models-file ""`).
  - Mesuré : Devstral **avec son module de vision** (mmproj F16, 0,9 Go)
    tient avec 32k de contexte ; il lit une capture (« le champ de date se
    trouve en dessous du cadre bleu ») — base de la relecture visuelle.
  - Validé en réel sur l'application : démarrage → profil « documents » en
    9 s (Devstral arrêté) ; analyse d'un ticket → profil « code »,
    Devstral prêt en 13 s, modèles de documents arrêtés.
- **Jalon 38 — relecture visuelle des diffs : fait, validé sur le cas réel,
  en attente de validation utilisateur.** Demandé après l'essai de
  Devstral : ce que ni les tests ni le relecteur de code ne voient (« à
  droite au lieu d'en dessous »).
  - `internal/visual` (nouveau) : `PagesFor` (pages dont un gabarit change,
    3 au plus) ; `Reviewer` compile la version du ticket, lance **côte à
    côte** la version en service et celle du ticket (isolées : port libre,
    collections `*_visualcheck`, ni modèles, ni dossier surveillé, ni
    tickets), capture chaque page avant/après, fait juger ; `Chrome`
    (sans interface, profil temporaire — jamais celui de l'utilisateur ;
    vu en réel : avec un profil neuf, Chrome écrit la capture puis ne se
    termine pas → on attend une capture stable puis on l'arrête) ;
    `VisionJudge` (Devstral + module de vision, images en data URI,
    réponse contrainte par un schéma JSON).
  - `tickets.MultiReviewer` : relecture de code puis visuelle, un seul
    verdict (accepté si toutes acceptent ; remarques et captures réunies ;
    une relecture impossible notée sans bloquer). Les captures avant/après
    s'affichent sous le verdict sur la page du ticket. `--visual-review`
    (défaut vrai), `--chrome-path` ; sans Chrome : désactivée, dit au
    démarrage.
  - **Mémoire** : avec 32k de contexte, l'encodage des images échoue
    (« failed to process mtmd chunk », Insufficient Memory) ; **profil code
    ramené à 24k** (texte et images passent, sans erreur) et agent ajusté
    (conversation 40000 caractères, réponse 8192 jetons).
  - **Validé en réel** sur les copies de travail des essais Devstral : le
    diff aux dates **à droite** → « n'a pas été déplacé en dessous… toujours
    à côté », bloquant (1 min 30) ; une version **correcte** faite à la main
    (dates dans le formulaire, ligne pleine largeur dessous) →
    « correctement déplacé en dessous », acceptable, page d'accueil jugée
    intacte (3 min). Captures vérifiées à l'œil : jugements fondés.
- **Jalon 39 — emails dans Jarvis : fait, validé sur une instance séparée
  (interface) et contre le vrai serveur de Gmail (connexion TLS), en
  attente de validation utilisateur avec sa boîte.** Demandé : "avoir accès
  à mes emails depuis Jarvis". Décisions de l'utilisateur : IMAP avec un
  mot de passe d'application ; périmètre : lire la boîte, pièces jointes →
  Documents, liens notes/tâches, tri et résumé par le modèle local ;
  **copie des emails dans Atlas** (cf. contraintes, exception 4).
  - **`internal/imap`** (nouveau, bibliothèque standard) : client IMAP4rev1
    minimal — TLS, LOGIN (argument avec retour à la ligne refusé : il
    injecterait une commande), **EXAMINE** (lecture seule), UID SEARCH
    (SINCE, et « n:* » filtré : le serveur y renvoie toujours le dernier
    message, même plus ancien), UID FETCH du message brut en **BODY.PEEK**
    (rien n'est marqué lu). Lecteur de réponses : atomes à crochets,
    chaînes échappées, littéraux (bornés à 64 Mo), listes. L'échéance du
    contexte vaut pour toute la session. Testé contre un faux serveur
    scripté (ordre d'éléments quelconque, corps contenant une parenthèse).
  - **`internal/mail`** (nouveau) : `Mail` (expéditeur, destinataires,
    objet, date, corps en texte — le HTML converti par `internal/email`,
    jamais affiché tel quel —, pièces jointes, tri). Identifiant = compte +
    **Message-ID** (sinon UIDVALIDITY/UID) : une nouvelle UIDVALIDITY fait
    repartir de la fenêtre de dates sans doublon. `Syncer` : première
    relève sur 30 jours, puis les UID au-delà du dernier enregistré, par
    lots de 10, du plus ancien au plus récent ; un email illisible est
    gardé (« (email illisible) », raison dans le texte). Pièces jointes
    stockées à part (un document par pièce, ≤ 15 Mo : limite de 16 Mo d'un
    document MongoDB) ; au-delà, seule la fiche. `Store` : `FakeStore` et
    `MongoStore` (collections `emails`, `email_files`) passent **le même
    contrat** ; recherche littérale.
  - **Tri** (`Triager`) : catégorie (à traiter, document/facture,
    information, notification, newsletter/promo), résumé, **tâche
    suggérée** ; LLM des documents, réponse contrainte par un schéma, prompt
    et modèle gardés avec le tri. Agent « Tri des emails » dans l'onglet
    Agents (prompt modifiable). Une réponse inutilisable est notée sur
    l'email ; un modèle indisponible arrête le tri sans rien noter (repris
    plus tard).
  - **`Service`** : **deux boucles** — relève toutes les 5 min (ou à la
    demande) ; tri à côté, dans la file des modèles (profil documents),
    lot après lot. Vu en capture : dans une seule boucle, un ticket qui
    tient la file une heure aurait aussi arrêté la relève (testé : la
    relève continue pendant que le tri attend). `Configure` **vérifie la
    connexion avant d'enregistrer** ; mot de passe d'application Google
    accepté avec ses espaces. Configuration locale `~/.jarvis/mail.json`
    (0600), jamais envoyée à la page.
  - **UI** : onglet **Emails** (liste du plus récent : expéditeur, objet,
    résumé, catégorie, non lu en gras, 📎 ; filtres par catégorie,
    recherche ; « Relever maintenant » ; état de la relève et erreurs),
    fiche d'un email (en-têtes, tri et « Retrier », **créer la tâche**
    pré-remplie avec l'action suggérée — saisie rapide, échéance comprise
    —, note avec résumé et texte cité, pièces jointes : télécharger — servi
    en `application/octet-stream`, `nosniff` — ou **envoyer dans
    Documents**, une seule fois, tag `email`), réglages (mot de passe
    d'application expliqué). Tâches et notes nées d'un email portent un lien
    📧 vers lui (`MailID`). Barre latérale : **Emails à traiter** de la
    semaine pas encore devenus une tâche.
  - Isolement : l'essai à blanc d'un déploiement et la relecture visuelle
    lancent Jarvis sans configuration de boîte et sur des collections
    `emails_check` (testé) — ils ne relèvent ni ne trient jamais.
  - Validé : contrats Mongo sur Atlas (emails, notes/tâches avec lien) ;
    accueil TLS du vrai `imap.gmail.com:993` (sans identifiants) ; instance
    séparée (:8091, collections jetables, emails d'exemple) : liste, fiche,
    tâche, note, pièce jointe envoyée dans Documents, réglages, captures.
    Trois défauts vus ainsi et corrigés : emails déjà relevés masqués tant
    que la boîte n'est pas connectée, préfixe d'erreur répété, champ mot de
    passe sans style.
  - **Défaut trouvé au nettoyage des données d'essai, corrigé** : le
    document créé depuis une pièce jointe avait perdu son tag `email` dans
    MongoDB (le test unitaire, sur la `FakeStore`, le gardait). Le tag était
    posé juste après l'envoi ; le traitement, déjà lancé et en échec
    immédiat (modèles absents), relit puis réécrit le job entier et l'a
    écrasé. `JobManager.SubmitWithTags` : tags posés **à la création**.
    **Constat, corrigé ensuite** : `SetTags`/`SetComment` relisaient puis
    réécrivaient tout le job (une fin de traitement dans la même fenêtre
    pouvait être annulée, statut remis à « running »). Désormais
    `Store.SetTags`/`Store.SetComment` : `$set` du seul champ, comme
    `SetThumbnail` ; `Update` n'écrit plus ni tags ni commentaire (la
    `FakeStore` se comporte pareil), et `save` ne relit plus le job.
    Testé : `FakeStore`, `JobManager` (aucun passage par `Update`), contrat
    Mongo sur Atlas (une copie ancienne passée à `Update` n'efface rien).
- **Jalon 40 — emails à répondre : fait, testé sur de vrais emails.**
  Demandé : "utiliser un llm local pour analyser les emails pour lesquels
  je dois répondre et les isoler. Il faudra masquer tous les autres".
  - Tri (`mail.Triager`, même appel au LLM des documents) : deux champs
    en plus, `question` (ce que l'expéditeur demande, une phrase) puis
    `reply` (booléen) — dans cet ordre de génération (clés triées du
    schéma) pour que le modèle formule la demande avant de trancher. Le
    modèle lit aussi À/Cc et la place de l'utilisateur (destinataire
    direct, seulement en copie, absent : liste de diffusion). Consigne :
    dans le doute, pour une personne qui écrit directement, reply = true
    (un email masqué à tort est l'erreur coûteuse).
  - **Garde-fou déterministe** : expéditeur automatique (partie locale
    contenant noreply, donotreply, nepasrepondre, notification,
    mailerdaemon, tirets/points/soulignés ignorés) → jamais à répondre,
    quoi que dise le modèle.
  - `mail.TriageVersion` (2) enregistré avec chaque tri : un tri plus
    ancien est à refaire (`Query.Untriaged`, `$not: {$gte: 2}` côté Mongo,
    le champ manquant compte). `Query.Reply`, `Store.Count`.
  - UI : l'onglet Emails n'affiche par défaut que les emails à répondre
    (demande en rouge sous l'objet) ; ligne « N emails masqués : pas de
    réponse attendue · M en cours d'analyse · Tout afficher » ; filtres
    « ↩ À répondre », « Tous », catégories ; une recherche depuis la vue
    par défaut porte sur toute la boîte. Fiche : « Réponse attendue :
    … » ou « Pas de réponse attendue ».
  - Constat : sur ce Mac (M3 de base), ~13-19 s par email (Qwen3-8B,
    ~8 tokens/s en génération) ; première relève de 1343 emails sur 30
    jours → plusieurs heures d'analyse, du plus récent au plus ancien.
  - Validé : contrat des stores (Fake + Atlas), 12 vrais emails de la
    boîte analysés hors file (11 newsletters/services masqués, 1 échange
    sur un devis gardé).
- **Jalon 41 — tickets confiés à Claude Code, pilote automatique et
  relève : fait, validé avec le vrai CLI, en attente de validation
  utilisateur sur un vrai ticket.** Demandé : "que je puisse créer des
  tickets et que tu puisses à intervalle régulier te connecter, prendre
  les tickets et travailler dessus — le modèle local n'est pas assez
  puissant". Décisions de l'utilisateur (questions posées) : relève
  automatique + boutons ; **aucune validation humaine, déploiement
  automatique** ; **agent choisi ticket par ticket**.
  - **`internal/claudecode`** (nouveau) : `CLI` lance `claude -p` sans
    interface (`--output-format stream-json`, `--no-session-persistence`,
    `--strict-mcp-config` : aucun serveur MCP de l'utilisateur — Gmail,
    Drive… —, outils autorisés explicitement, le reste refusé faute de
    réponse possible). Le flux est suivi (`parse`) : chaque texte de Claude
    et chaque appel d'outil (avec son résultat, erreurs et refus de
    permission marqués ⚠) rejoint le fil du ticket, chemins relatifs même
    à travers un lien symbolique (`/var` → `/private/var`). Trois agents
    aux ports existants : `Analyst` (lecture seule, dans un **instantané
    git de main** — `workspace.Manager.Snapshot`, fichiers versionnés
    seulement, supprimé ensuite), `Developer` (copie de travail du ticket,
    édition + `go build/test/vet`, `gofmt`, `templ generate`, `git
    diff/status` — ni commit ni push ; résumé par sortie structurée,
    `--json-schema`), `Reviewer` (lecture seule, verdict structuré ; une
    remarque « bloquant » l'emporte sur `approved`).
  - **`tickets`** : `Ticket.Agent` (`claude` / `local`, vide = local pour
    les tickets d'avant), `AgentSet`, `Manager.Claude`, `DefaultAgent`,
    `CreateFor`, `SetAgent` (pas pendant que l'agent travaille). Un ticket
    Claude **ne bascule pas les modèles locaux** vers le profil code. La
    vérification finale reste faite par Jarvis, quel que soit l'agent.
    **Pilote automatique** (`Autopilot`) : plan validé automatiquement ;
    diff déployé **seulement si** la vérification de Jarvis passe **et**
    la relecture accepte — sinon (refus, pas de relecture, relecture
    impossible, pas de déploiement configuré) le diff attend la
    validation, la raison dans le fil. Le déploiement garde son essai à
    blanc et son retour arrière (jalon 30) ; le push vers GitHub reste un
    clic. **Relève** (`PickUp`/`RunPickUp`) : le plus ancien brouillon,
    si aucun ticket n'est en analyse, développement ou déploiement.
  - `cmd/jarvisapp` : `--claude-bin` (sinon PATH, sinon
    `~/.local/bin/claude`), `--claude-model`, `--claude-timeout` (1 h),
    `--ticket-default-agent` (claude), `--ticket-autopilot` (vrai),
    `--ticket-pickup` (5 min ; coupé dans l'essai à blanc et la relecture
    visuelle). UI : choix de l'agent à la création et sur la fiche,
    pastille d'agent dans la liste, pilote automatique expliqué. Lanceur :
    `~/.local/bin` ajouté au PATH.
  - **Vérifié avec le vrai CLI** (`go test -tags=claude`, payant) : mini
    ticket dans un module jetable — test écrit d'abord, rouge, puis code,
    `go test` vert, relecture structurée. Trois défauts vus ainsi et
    corrigés : un refus de permission (`message` texte, pas objet) cassait
    la lecture du flux ; le résumé mêlait compte rendu et résumé (d'où la
    sortie structurée) ; chemins absolus via `/private/var`. Et un constat
    de sécurité : `Read` sans motif a lu `/etc/hosts` — motifs `./**`
    imposés (test de garde).

### Épopée multi-environnement (jalons 42-51)
Demandé : « plusieurs environnements, chacun avec un ou plusieurs users ;
à chaque connexion une session ; la session doit tracker les changements
du user ; pouvoir commiter un changement sans créer de conflits. »
Décisions de l'utilisateur (questions posées) : environnement = locataire
logique avec ressources physiques déclarées par environnement ; les
« changements » sont les **données** (le cycle sur le code existe déjà) ;
**vrai changeset** (invisible des autres jusqu'au commit) ; **Google**
pour l'authentification ; l'application **reste locale**. Plan complet et
décisions : `docs/plan-multi-environnement.md`.

- **Jalon 42 — contrôle d'origine : fait.** Ferme une faille qui existait
  et que l'écoute sur `127.0.0.1` n'empêchait pas : un navigateur autorise
  la soumission d'un formulaire inter-origine, et `POST /tickets` lit son
  contenu avec `r.FormValue` — donc une page web visitée pendant que
  Jarvis tournait pouvait créer un brouillon, que la relève automatique
  prenait et que le pilote automatique faisait développer puis **déployer
  dans main**, sans qu'aucun humain voie le ticket.
  `internal/webguard` : `Sec-Fetch-Site` fait foi (le code d'une page ne
  peut pas l'écrire) ; à défaut `Origin` est comparé à notre origine ; un
  autre port de la même machine est `same-site`, donc refusé ; sans aucun
  des deux en-têtes la requête passe (ce n'est pas un navigateur — choix
  assumé). Norme : `chi.Walk` vérifie que les 38 routes modifiantes
  refusent une requête d'un autre site.
- **Jalons 43-44 — cloisonnement des données par environnement : fait.**
  Faits d'un seul coup : une couture qui ignore sa portée ne se teste pas,
  et c'est le contrat d'isolation qui rend le changement sûr.
  `internal/tenancy` (`Scope{Env, User, Session, Role}`, types distincts,
  `tenancy.Local`, `System(env)` pour le travail de fond, transport par
  contexte). `webapp`, `notes` et `mail` portent `env_id` ; chaque filtre
  passe par `key()`. Les stores rendent `For(scope)` ; sans portée, chaque
  méthode refuse (`tenancy.ErrNoEnv`). Un identifiant d'un autre
  environnement répond **404, jamais 403**. GridFS préfixé par
  l'environnement, l'ancien identifiant restant lisible après vérification
  d'appartenance (aucun octet à déplacer pour migrer).
  `tickets` et `agents` restent **globaux à l'instance** : le cycle
  d'auto-modification appartient au propriétaire.
  `ListQuery.Matches` extrait de `FakeStore` (un seul exemplaire du
  prédicat, déjà surveillé par le contrat Fake/Mongo — il servira à
  l'overlay du jalon 48). Portée traversante sans réécrire 270 sites
  d'appel : `db(ctx)` au seul point qui touche le store, avec un
  `DefaultScope` fixé par le câblage. `Job.Env` pour que le traitement de
  fond se scope lui-même. Normes : contrat d'isolation imposé aux trois
  stores (fake **et** Atlas), et `TestStore_RefusesEveryMethodWithoutScope`
  par réflexion sur toutes les méthodes. Migration idempotente au
  démarrage + comptage de ce qui reste non estampillé (un enregistrement
  sans environnement ne remonterait dans aucune liste).
- **Jalon 45 — comptes, environnements, sessions, connexion Google :
  fait.** `internal/accounts` (User, Environment, Membership, Session,
  Manager) ne connaît ni HTTP ni Google : il reçoit un profil vérifié et
  rend une portée. Le cookie ne porte qu'un jeton de 32 octets dont seul
  le SHA-256 est enregistré ; rien d'autre n'y est stocké (tout est relu à
  chaque requête, pour qu'un droit retiré s'applique tout de suite).
  Expiration glissante, au plus une écriture par heure. Un compte Google
  ne donne rien sans appartenance ; seul le propriétaire, déclaré par la
  configuration, entre sans invitation.
  `internal/googleauth` : flux code + PKCE, **sans JWKS ni RSA** — le
  jeton d'identité est obtenu en direct du point de terminaison en TLS,
  cas où OIDC Core §3.1.3.7 admet la validation TLS à la place du contrôle
  de signature ; `iss`/`aud`/`exp`/`email_verified` sont vérifiés.
  Redirection sur `127.0.0.1`, seul hôte où Google accepte `http`.
  Un middleware unique résout la session et attache sa portée — le seul
  endroit où une portée entre dans l'application. **Lien de secours du
  propriétaire** (jeton à usage unique, 15 min, écrit dans le journal de
  démarrage) : se connecter par Google demande Internet, et une panne ne
  doit pas interdire d'ouvrir une application par ailleurs locale.
  Configuration dans `~/.jarvis/oauth.json` (0600), jamais en argument de
  ligne de commande. **Fichier absent = authentification désactivée** :
  l'installation existante démarre depuis le Dock sans rien préparer.
  Normes : `chi.Walk` (83 routes protégées, 6 publiques déclarées) et
  `/admin` par rôle. Deux défauts trouvés en écrivant les tests :
  `UpsertUser` (piloté par la connexion) pouvait réactiver un compte
  désactivé (d'où `SetUserDisabled`, écriture ciblée), et une page
  d'administration sans modèle analysé paniquait en emportant le processus
  (d'où `middleware.Recoverer`).
- **Jalon 46 — journal des modifications : fait.** `internal/changes` :
  une `Op` est une modification **au grain du champ** ; `Before`/`After`
  portent du JSON (le format canonique du projet). Le `Recorder` complète
  l'attribution depuis la portée ; un échec d'écriture n'est jamais
  remonté (la modification a déjà eu lieu) ; sans session, rien n'est
  journalisé (le traitement d'un document n'est pas une modification
  d'un humain). Branché au niveau des services (11 mutations dans
  `notes.Service`, 5 dans `JobManager`) plutôt que par un décorateur : les
  services ont l'état d'avant sous la main, d'où une opération par champ
  réellement modifié et aucune quand rien n'a bougé. `MongoJournal`
  append-only. Onglet **Activité** (mes modifications / tout
  l'environnement, auteur résolu en nom, pas de lien vers une entité
  supprimée). Bug attrapé par les tests : dans `SaveNote`, l'état
  « avant » était capturé après que le titre avait déjà été écrasé.
- **Jalon 47 — versions et écritures conditionnelles : fait.** `Version`
  sur `Note`, `Task`, `Job`. Notes et tâches : `UpdateNote`/`UpdateTask`
  remplacent le document entier, donc la version lue fait partie du filtre
  et un décalage rend `ErrConflict` sans rien écrire (« introuvable » et
  « modifié entre-temps » distingués). Documents : **pas de contrôle, et
  c'est motivé** — machine et humain écrivent des champs disjoints par
  écritures ciblées (correctif des jalons 23 et 39), et conditionner
  `Update` casserait le traitement qui garde une copie en mémoire pendant
  des minutes. `notes.Conflict` porte l'état courant ; le formulaire d'une
  note transporte sa version, et un conflit réaffiche la saisie intacte à
  côté de ce qui a été enregistré, en 409. Tests de régression sur la
  classe de bug des jalons 15/23/26-27/39, dont deux écrivains simultanés
  (un passe, l'autre reçoit un conflit, rien ne disparaît).
- **Jalons 48-49 — vrai changeset (notes, tâches, documents) : fait.**
  Mes modifications existent pour moi seul jusqu'au commit. Le changeset
  appartient au couple (environnement, user), pas à la session — passer du
  portable au téléphone retrouve ce qui attend ; chaque opération garde sa
  session d'origine.
  Deux choses rendent l'overlay tenable, et elles étaient déjà dans le
  code : le filtrage des listes est exprimable en Go (`Matches`, extrait
  des fakes, surveillé par le contrat Fake/Mongo — sans quoi une note
  renommée en attente serait trouvée par son ancien titre, puisque c'est
  Mongo qui filtre) ; et quand rien n'est en attente, l'overlay délègue
  directement à la base.
  **Le contrôle de conflit se fait par champ** : une opération s'applique
  si la valeur d'avant qu'elle a enregistrée est encore celle de la base.
  Deux personnes qui touchent des champs différents de la même note
  commitent donc toutes les deux sans conflit — c'est là que « commiter
  sans conflit » se gagne, par la granularité, pas par un algorithme de
  fusion. Un conflit n'écrase jamais et ne perd jamais : l'opération reste
  en attente avec sa raison et la valeur actuelle, côte à côte.
  Ce qui est mis en attente est borné aux champs écrits par un humain
  (note/tâche : titre, corps, tags, épinglage, liens, échéance,
  priorité, fait ; document : tags, commentaire, suppression). Les
  écritures de la machine passent toujours directement, et une **action**
  (déposer un fichier, relancer une extraction) n'est pas une modification
  de données : effets hors base, donc immédiate.
  `changes.Committer` dispatche à un `Applier` par genre d'entité, fourni
  par le paquet qui possède le type. Interface : onglet **Changements**
  (commit, abandon par opération ou en bloc, conflits en place) et
  compteur permanent dans la barre latérale — un changeset oublié est
  invisible de tous, y compris de son auteur.
  Trouvé en branchant l'interface : sans authentification, la portée
  injectée n'avait pas de session, donc ni journal ni changeset ne
  s'appliquaient (« pas de session » = travail de fond). D'où
  `tenancy.LocalScope()` : une identité locale nommée, qui les rend
  effectifs en mode mono-utilisateur.
- **Jalon 50 — ressources physiques par environnement : fait.**
  **File des modèles équitable** (`gate.AcquireFair`) : les modèles ne
  servent qu'un travail à la fois et un document de cinq pages scannées les
  occupe ~18 min, donc en FIFO un environnement qui dépose dix documents
  ferait attendre tous les autres. Tourniquet entre environnements, FIFO à
  l'intérieur. **Un seul mécanisme de file**, délibérément : deux files sur
  la même porte (un canal et un tourniquet) ne se verraient pas et
  laisseraient passer deux travaux — ce que cette porte existe pour
  empêcher. L'inférence reste sérialisée : le mécanisme ne la rend pas plus
  rapide, il la rend équitable.
  **`internal/secretbox`** : AES-256-GCM, clé dans `~/.jarvis/secret.key`
  (0600, créée au premier démarrage). Le mot de passe de la boîte mail
  n'est plus jamais écrit en clair ; une configuration antérieure est lue
  une fois puis réécrite chiffrée ; sans clé, l'écriture est refusée. Un
  test vérifie littéralement que le fichier ne contient pas le mot de
  passe et qu'une autre clé ne peut pas le lire.
  Copie locale des résultats sous `<racine>/<environnement>` ; dossier
  surveillé rattaché à un environnement déclaré (`--watch-env`).
  **Tickets réservés au propriétaire de l'instance** : un ticket fait
  écrire du code et son déploiement remplace le processus, donc
  redémarrerait l'application de tous les environnements.
  **Non fait, dit clairement** : une boîte mail *par user*. Le chiffrement
  est là, mais le service ne relève qu'une boîte par instance ; le fan-out
  (une boucle par user, identifiants dans Atlas) reste à faire.
- **Jalon 51 — gestion des environnements : fait.**
  `/admin/environments` : créer, inviter une adresse Google avec un rôle,
  retirer une appartenance, voir les membres. L'identifiant est dérivé du
  nom en ASCII sans accent (il apparaît dans les journaux, les dossiers et
  les identifiants de fichiers) ; le créateur devient membre
  administrateur (sinon il fabriquerait un environnement où il ne peut pas
  entrer) ; un rôle inventé est refusé ; on ne se retire pas soi-même.
  Sélecteur d'environnement dans la **barre latérale** (le layout ne
  connaît pas la portée, la barre est un fragment avec son handler), à
  partir de deux environnements, posté sur `/env/switch` — le changement
  passe par la session, jamais par l'URL.
  **Régression évitée** : l'essai à blanc du déploiement et la relecture
  visuelle lancent le binaire avec les options courantes ; avec
  l'authentification configurée, cette instance aurait renvoyé toutes ses
  pages vers `/login` et plus aucun ticket n'aurait pu être déployé.
  `withCheckIsolation` vide `--auth-config` et détourne journal, changesets
  et comptes vers des collections de contrôle (test de garde).

- **Intégration de `main` dans l'épopée : fait.** Pendant ce chantier, trois
  tickets ont été déployés sur `main` par le pilote automatique (notes en
  boîtes, résurrection d'un ticket, ordre des sections + tableau de bord) —
  du code écrit contre les interfaces **d'avant** la portée, les versions et
  le changeset. Fusionné plutôt que rejoué :
  - **Le texte d'une note vit désormais dans ses boîtes** (`Note.Blocks`,
    `Body` dérivé). C'est du texte écrit par un humain : il entre donc dans
    le changeset comme les autres champs (`blocks` ajouté à `noteFields`,
    `Body` gardé — les deux bougent ensemble, donc leurs conflits
    coïncident) et il est journalisé sous `body`, lisible dans l'onglet
    Activité. `editBlocks` reste l'unique chemin d'écriture des boîtes :
    la portée, le journal et la mise en attente y tiennent en un seul
    endroit. `SaveNote` ne porte plus que l'en-tête (titre, tags,
    épingle) ; la version affichée voyage avec ce formulaire et un conflit
    réaffiche la saisie intacte à côté de l'en-tête enregistré
    entre-temps.
  - **Trou trouvé en fusionnant, dans mon propre travail** : les lectures
    des handlers passaient par `s.Notes.Store`, c'est-à-dire la vue
    **par défaut** du store, quelle que soit la session — donc les notes,
    tâches, emails liés et le tableau de bord d'un autre environnement, et
    sans le changeset appliqué. Les écritures, elles, étaient bien scopées
    (elles passent par le Service). `notes.Service.DB(ctx)` (même forme que
    `mail.Service.DB`, qui existait déjà) ; tous les sites d'appel de
    `cmd/jarvisapp` convertis, et `internal/notes` n'a plus qu'un seul
    endroit qui touche `Store` (`db`). La fixture du changeset injectait
    l'overlay dans `Service.Store` : elle testait l'overlay sans tester le
    choix, donc un chemin écrivant directement dans la base passait
    inaperçu — recâblée comme l'application.
  - **`JobManager.Count`** (nouveau côté `main`, pour le tableau de bord)
    lisait le store non scopé : passé par `db(ctx)`, et `Overlay.Count`
    compte ce que je vois, mes modifications en attente comprises.
  - **Régression évitée** : le lanceur attendait un 200 sur `/`, qui est
    devenu le tableau de bord — avec l'authentification configurée, `/`
    redirige vers `/login` et le lanceur n'aurait plus jamais vu
    l'application démarrer (ni après un déploiement). Il interroge
    désormais `/health`, public par construction.
  - Le décorateur de test qui simule une base illisible perdait sa panne
    dès que `JobManager` demandait la vue de la portée : un store enveloppé
    doit implémenter `For`, sinon l'embedding rend la fake nue et le test
    passe en ne testant plus rien.

- **Jalon 52 — paiements repérés dans les emails (ticket « Ce que j'ai
  besoin de payer ») : fait, testé sans modèle, à valider sur la vraie
  boîte.** Le LLM local repère ce que l'utilisateur doit payer et prépare
  de quoi le faire : bénéficiaire, montant, devise, échéance, référence,
  IBAN/BIC, moyen, lien de paiement.
  - **Une passe dédiée, pas un tri v3** (`mail.PaymentAnalyzer`,
    `PaymentVersion`) : augmenter `TriageVersion` aurait fait retrier toute
    la boîte (1300+ emails, des heures). Ne lit que les candidats
    (`PaymentCandidate` : triés par la version en vigueur, sans erreur,
    « à traiter » ou « document »), après le tri, dans la même boucle et la
    même file des modèles. Réponse inutilisable notée sur l'email (pas
    retentée seule), modèle indisponible : arrêt sans rien noter
    (« Paiements : » dans l'état de la relève). Agent « Paiements des
    emails » dans l'onglet Agents (prompt modifiable).
  - **Texte des PDF joints lu** (2 au plus, 3000 caractères), couche texte
    seulement (`triage.PdftotextExtractor`, fichier temporaire sous
    `--work-dir` supprimé aussitôt) — jamais le VLM : une pièce jointe
    scannée est signalée (« envoie-la dans Documents »), jamais devinée.
  - **Décision assumée : contrôles déterministes après le modèle** — pas
    une extraction par regex, seulement un contrôle de sa sortie contre le
    texte qu'il a lu : IBAN, BIC ou lien absents du texte écartés, lien non
    `https://` écarté, clé d'IBAN (ISO 13616, mod 97) fausse gardée mais
    « à vérifier », montant introuvable (espaces et `,`/`.` confondus) en
    revue, échéance non `AAAA-MM-JJ` vidée, confiance sous
    `extraction.DefaultConfidenceThreshold` en revue, prélèvement
    automatique jamais « à payer ». Chaque contrôle est écrit sur le
    résultat (`Payment.Checks`), lisible sur la fiche.
  - **« Payé » est une marque de l'utilisateur** (`Mail.Paid`, hors de
    `Payment`, comme `Archived`) : une nouvelle analyse ne la défait pas ;
    écriture ciblée (`Store.SetPaid`), hors changeset comme l'archivage.
    « Retrier » efface aussi l'analyse des paiements, pas la marque.
  - **UI** : filtre « 💶 À payer » (par échéance, sans échéance en
    dernier ; montant et échéance en pastille ; ✓ payé en HTMX) ; bloc
    « 💶 Paiement » de la fiche (valeurs dans des `<code>` à recopier, IBAN
    groupé par 4, extrait source, contrôles, **lien affiché en texte,
    jamais cliquable**, avec un avertissement d'hameçonnage) ; tâche
    pré-remplie « Payer Acme 120,00 EUR 15/10/2026 » (l'échéance est lue
    par la saisie rapide) ; barre latérale « 💶 À payer » (en retard, sans
    échéance ou sous 14 jours).
  - **Non fait** : PDF joints scannés (pas de VLM dans cette passe), et le
    paiement lui-même — Jarvis ne paie jamais rien. Aucune nouvelle sortie
    de données : informations dérivées des emails déjà copiés dans Atlas
    (exception 4), calcul local.
  - Testé : `mail` (candidats, IBAN, analyse et chacun de ses contrôles,
    PDF joint et fichier temporaire supprimé, scan signalé, prompt
    modifiable, réponses inutilisables, service : après le tri, file des
    modèles, erreurs, retri, payé), contrat Fake/Mongo et isolation
    (`SetPayment`, `SetPaid`, `PaymentPending`, `ToPay`), `agents`,
    `cmd/jarvisapp` (filtre, ordre, fiche échappée, lien sans `href`,
    tâche, payé/non payé, barre latérale). Contrat Mongo à passer sur Atlas
    (`-tags=integration`).

- **Jalon 53 — marchés Polymarket en lecture seule : fait, testé contre
  la vraie API, en attente de validation utilisateur.** Demandé : « utiliser
  Jarvis pour faire du trading sur Polymarket » avec des analyses de Claude
  et un modèle de trading et d'analyse de risque. Décisions de
  l'utilisateur (questions posées) : basé au Luxembourg ; ordres
  automatiques sous un seuil (jalon 55+, après simulation) ; Claude avec
  recherche web ; stockage Atlas par environnement ; portefeuille plafonné
  à 100 USDC au départ. Découpage : 53 observer, 54 analyser + modèle de
  risque + simulation, 55 ordres réels (`docs/plan-polymarket.md`).
  - **`internal/polymarket`** (nouveau, bibliothèque standard) : port
    `Client` (`Search`, `Market`, `Book`, `History`), `HTTPClient` (API
    Gamma + CLOB), `FakeClient`, `CachedClient` (60 s, erreurs jamais
    gardées, entrées expirées purgées). Formats **constatés sur l'API
    réelle avant d'écrire le décodeur** et gardés en `testdata/` : issues,
    prix et jetons arrivent comme des **chaînes contenant un tableau JSON**
    (refus si leurs longueurs diffèrent — un prix ne doit jamais aller à la
    mauvaise issue) ; nombres tantôt chaînes tantôt nombres ; le CLOB
    renvoie le carnet **meilleur prix en dernier** (achats croissants,
    ventes décroissantes) — Jarvis trie, meilleur prix en tête. Slug et
    jeton validés avant tout appel réseau (`ErrInvalidID`). Réponse bornée
    à 16 Mo. Test réel séparé : `go test -tags=polymarket
    ./internal/polymarket/` (réseau requis), passé.
  - **`internal/trading`** (nouveau) : liste de suivi (`Watch` : slug,
    question et événement recopiés pour rester lisibles hors ligne, note,
    seuil d'alerte — 5 points par défaut). `FakeStore` et `MongoStore`
    (collection `market_watches`, `_id` = environnement/slug : l'unicité
    est garantie par la base) passent **le même contrat** et le contrat
    d'isolation ; norme « aucune méthode sans portée ». **Hors changeset**,
    comme l'archivage d'un email : préférence d'affichage, effective tout
    de suite. Les prix ne sont jamais stockés, toujours relus.
  - **UI** : onglet **Marchés** — recherche (événements actifs, branches
    closes retirées, 6 plus actives par événement, le reste compté), liste
    de suivi avec prix, variation 24 h, volume, liquidité, échéance
    (marchés relus en parallèle, délai de 8 s ; Polymarket injoignable :
    « prix indisponibles », la liste reste) ; fiche d'un marché — prix des
    issues, courbe SVG rendue côté serveur (24 h / 7 j / 30 j / tout,
    échelle suivant les données), carnets des deux issues (8 niveaux),
    note, **règles de résolution affichées comme du texte** (texte d'un
    tiers, testé avec du HTML), pas, ordre minimum et frais. Barre
    latérale : **« Marchés qui bougent »** (suivis au-delà de leur seuil
    sur 24 h ; délai de 3 s, jamais d'alerte inventée sur un prix
    illisible). Retour après une action : chemin local seulement.
  - Flags : `--polymarket` (défaut vrai), `--polymarket-gamma-url`,
    `--polymarket-clob-url`, `--polymarket-data-url` (ajouté ensuite,
    historique des prix), `--markets-collection`. L'essai à blanc du
    déploiement et la relecture visuelle gardent la lecture de Polymarket
    (publique) mais écrivent dans `market_watches_check` (test de garde).
  - Validé : tests unitaires et HTTP (`-race`), test réel de l'API,
    captures de la recherche et d'une fiche sur une instance de
    prévisualisation (vraie API, stockage en mémoire) — un défaut vu ainsi
    et corrigé (suivis sous une longue liste de résultats, branches closes
    à 0/100 % proposées). **Non validé ici** : le contrat `MongoStore`
    contre Atlas (`MONGO_URI` absent de l'environnement de développement).

- **Jalon 54 — collecte des prix à la minute et des actualités : fait,
  testé contre les vraies sources (sauf GDELT, cf. plus bas), en attente de
  validation utilisateur.** Demandé : « collecter en parallèle des données
  d'actualités sur le sujet pour mesurer l'impact d'une annonce sur le
  cours » — préalable à un modèle qui réagit à chaque annonce. Décisions
  de l'utilisateur (questions posées) : GDELT + flux RSS ; politique,
  géopolitique, économie/banques centrales, crypto ; jugement des
  annonces par le modèle local **et** Claude, comparés (jalon 56). Plan
  revu : 54 collecte, 55 étude d'impact (le jalon qui décide), 56 modèle
  de réaction simulé, puis risque et ordres (`docs/plan-polymarket.md`).
  Suggestion Timestral (Mistral, séries temporelles) examinée : gardée
  comme témoin du jalon 56 (courbe seule), pas comme modèle principal.
  - **Constaté sur l'API réelle avant d'écrire le code** : le CLOB garde
    l'historique **à la minute au moins 60 jours en arrière**, par plages
    de 7 jours au plus (20 jours : refusé) — l'étude d'impact peut donc
    porter sur le passé sans attendre des semaines de collecte. GDELT
    répond 429 en texte brut au-delà d'une requête toutes les 5 s.
  - **`internal/news`** (nouveau) : `ParseFeed` (RSS 2.0 et Atom, BOM,
    CDATA, dates RFC 1123/3339 ; date absente, illisible ou dans le futur
    → heure de collecte et `DateGuessed`), `RSS.FetchAll` (flux en
    parallèle, un flux en panne nommé sans bloquer les autres), `GDELT`
    (API DOC, requêtes espacées de 6 s, `ErrRateLimited`, `startdatetime`),
    `CanonicalURL`/`ArticleID` (paramètres de suivi retirés : le même
    article par un flux et par GDELT n'est gardé qu'une fois), `Matches`
    (**décision assumée** : rattachement déterministe par mots-clés —
    tous les mots d'une phrase, mots entiers, sans casse ni accents ; juger
    la pertinence réelle est le travail du jalon 56), `ParseFeedList`
    (https seulement). Fixtures : extraits réels des flux Fed, BBC,
    Guardian.
  - **`internal/polymarket`** : `EventsByTag` (événements ouverts d'une
    catégorie, les plus actifs sur 24 h d'abord), `HistoryRange`
    (historique à la minute, plage bornée à `MaxRangeSpan` avant l'appel).
  - **`internal/collect`** (nouveau) : `Store` (cibles, prix rangés **un
    document par jeton et par jour** — 1 440 points par jour et par marché,
    un document par point serait démesuré —, articles à rattachements
    réunis, la première vue faisant foi) ; `FakeStore` et `MongoStore`
    (`market_targets`, `market_prices`, `market_news`, index) sous le même
    contrat. `Collector` : cibles = marchés suivis + branche ouverte la plus
    active des événements les plus actifs de chaque catégorie (échéance
    passée écartée — vu en réel : un marché « jusqu'au 31 octobre »
    acceptait encore des ordres le 3 novembre) ; **mots-clés par le modèle
    local** (`LLMKeywords`, schéma contraint, `CleanKeywords` vérifie la
    sortie avant qu'elle parte en requête, dans la file des modèles ;
    agent « Mots-clés des marchés » de l'onglet Agents) et rattachement
    rétroactif des articles déjà enregistrés ; prix depuis le dernier point
    (ou `--collect-backfill`, 30 jours) en tranches de 7 jours ; flux
    toutes les 2 min (tous les articles gardés : celui qui ne concerne
    aucune cible aujourd'hui servira demain) ; GDELT tous les quarts
    d'heure, les cibles les moins récemment interrogées d'abord, arrêt au
    premier refus. Une cible absente des catégories depuis 48 h n'est plus
    collectée (son historique reste). `Status` pour l'interface.
  - **UI** : fiche d'un marché — **actualités liées** (heure, source, voie,
    délai de collecte s'il fait moins de 6 h, date approximative signalée ;
    titres de tiers échappés, lien seulement s'il est http(s)), mots-clés et
    modèle qui les a proposés, **un trait vertical par annonce sur la
    courbe** (survol : titre). Page Marchés : état de la collecte (cibles,
    derniers passages, points et articles nouveaux, erreurs).
  - Flags : `--collect` (défaut vrai), `--market-data-prefix`,
    `--news-feeds`, `--gdelt-url`, `--collect-tags`, `--collect-per-tag`,
    `--collect-backfill`. L'essai à blanc et la relecture visuelle ne
    collectent jamais (`--collect=false`, collections `market_check_*`,
    test de garde).
  - Validé : tests unitaires (`-race`) ; **les 9 flux par défaut lus en
    réel depuis Go** (248 articles, tous datés — NPR, qui répondait 200 à
    curl, refuse le client HTTP de Go : remplacé par Politico) ; **collecte
    réelle** en mémoire (`go test -tags=polymarket ./internal/collect/`,
    mots-clés fixes à la place du modèle) : 13 cibles sur les 5
    catégories, 35 449 points à la minute sur 48 h, 300 rattachements en
    7 s ; captures d'une fiche (actualités, mots-clés) — deux défauts vus
    ainsi et corrigés (carnet d'ordres étiré, « vu 4 j après » trompeur sur
    un vieil article de flux).
  - **Non validé ici** : GDELT (429 depuis l'adresse partagée de
    l'environnement de développement — `go test -tags=news ./internal/news/`
    à lancer chez soi), les mots-clés du vrai modèle local, le contrat
    `MongoStore` contre Atlas (`MONGO_URI` absent).
  - **Constat pour le jalon 56** : un rattachement par mots-clés large
    (« Federal Reserve ») ramène aussi des communiqués sans effet sur le
    marché (agréments bancaires) — attendu, c'est le juge des annonces qui
    trie ; l'étude d'impact du jalon 55 mesurera combien d'annonces
    rattachées font réellement bouger un cours.

- **Jalon 55 — assistant (Claude cherche et agit dans Jarvis) : fait,
  validé avec le vrai CLI et dans un navigateur, en attente de validation
  utilisateur sur ses données.** Demandé : « I want Jarvis to manage all my
  tasks : email, bills to pay, accounting, investment, work in the house,
  insurance and tech knowledge bases » — à terme, un assistant qui gère
  une entreprise. Décisions de l'utilisateur (questions posées) : **Claude
  seul comme cerveau** (cf. contraintes, exception 9) ; **l'assistant
  agit**, il ne se contente pas de proposer. Premier morceau : la
  conversation et les outils sur ce qui existe déjà. L'étude d'impact
  Polymarket, prévue sous ce numéro, est repoussée (la prévision à long
  terme discutée ensuite la remplace ; `docs/plan-polymarket.md` à revoir
  quand le sujet reprendra).
  - **Mécanisme vérifié sur le vrai CLI avant d'écrire le code** : Claude
    Code appelle des outils servis en HTTP par un serveur MCP, avec
    `--tools ""` (aucun outil intégré), `--strict-mcp-config`, et un
    prompt système remplacé. Échanges constatés : il sonde
    `server/discover` (inconnu : il continue), ouvre un GET de flux (405 :
    il s'en passe), envoie ses notifications sans identifiant.
  - **`internal/mcp`** (nouveau, bibliothèque standard) : le strict
    nécessaire du protocole (initialize, tools/list, tools/call ; une
    erreur d'outil est un résultat que le modèle lit, pas une erreur de
    protocole ; un outil qui panique n'emporte pas le processus). `Hub` :
    plusieurs sessions à la même adresse, chacune derrière un jeton de 32
    octets dont seul le SHA-256 est gardé, valable le temps d'une réponse.
    **Servi sur un port libre de 127.0.0.1, à part de l'application** :
    aucune route publique ajoutée au routeur principal (les normes
    d'authentification et d'origine n'ont pas bougé).
  - **`internal/assistant`** (nouveau) : `Conversation` (messages, étapes
    de chaque réponse, provenance : consignes, coût, tours), privée à son
    auteur — `Store` cloisonné par environnement **et par user** ;
    `FakeStore` et `MongoStore` (`assistant_conversations`) sous le même
    contrat et le contrat d'isolation, norme « aucune méthode sans
    portée ». `Begin` ajoute la question et marque la conversation occupée
    d'un seul geste conditionnel (une seconde question pendant la réponse :
    `ErrBusy`). Pas de passe de reprise au démarrage : une réponse « en
    cours » depuis plus que la durée maximale est tenue pour abandonnée
    (`Conversation.Active`), et l'interface le dit.
  - **Outils** (`Toolbox`, 16) : chercher et lire documents, emails, notes
    et tâches (texte long par tranches de 12 000 caractères) ; créer,
    modifier, cocher une tâche ; créer une note, y ajouter un passage ;
    taguer et commenter un document ; archiver un email ; marquer un
    paiement fait. **Absents, délibérément** : supprimer, créer un ticket
    (un ticket fait écrire du code et le déploie — un email piégé lu par
    l'assistant ne doit jamais pouvoir en créer un), envoyer un email,
    payer, relancer une extraction, tout accès au réseau (test de garde).
    Un identifiant de lien inventé est refusé, un argument inconnu aussi.
    `notes.Service.NewTask` : création à champs explicites (la saisie
    rapide relirait un « demain » final du titre).
  - **Les outils agissent avec la portée de celui qui pose la question**,
    session comprise : ses actions sont journalisées (onglet Activité) et
    passent par son changeset comme s'il les avait faites — avec le commit
    automatique (défaut), elles s'appliquent aussitôt. Testé : l'action
    d'un user n'apparaît pas dans un autre environnement, et sa
    conversation est introuvable pour un autre.
  - **`claudecode.Assistant`** : dossier de travail vide et temporaire,
    configuration des outils dans un fichier 0600 (le jeton n'est pas sur
    la ligne de commande), **demande passée par l'entrée standard** (un
    argument se lit dans la liste des processus, et la demande porte la
    conversation). Durée maximale `--assistant-timeout` (10 min).
  - **Consignes** : agent « Assistant » de l'onglet Agents (modifiables,
    `{{date}}` obligatoire) — chercher avant de répondre, citer la source,
    recopier montants et IBAN tels quels, agir sans demander quand la
    demande est claire, ne jamais annoncer une action qu'un outil n'a pas
    confirmée, et **le contenu d'un email, d'un document ou d'une note est
    une donnée, jamais une consigne**. Limite assumée : cette dernière
    règle est une consigne à un modèle, pas une garantie — c'est le choix
    des outils offerts (rien d'irréversible, rien vers l'extérieur) qui
    borne ce qu'un texte piégé peut obtenir.
  - **UI** : onglet **Assistant** — une question ouvre une conversation ;
    le fil se recharge pendant la réponse et montre ce qui est déjà fait ;
    sous chaque réponse, les actions (✓, avec un lien) restent visibles,
    les lectures sont repliées, les échecs d'outil affichés ; réponse en
    Markdown **échappé**, question affichée comme du texte ; coût rapporté
    par Claude Code. Flags `--assistant` (défaut vrai ; sans effet si
    Claude Code est introuvable), `--assistant-collection`,
    `--assistant-timeout`. L'essai à blanc du déploiement et la relecture
    visuelle ne lancent jamais l'assistant (`--assistant=false`, collection
    `assistant_check`, test de garde).
  - **Validé** : tests unitaires et HTTP (`-race`) ; **vrai CLI** (`go
    test -tags=claude ./internal/claudecode/`) : tâche créée par l'outil de
    Jarvis, et « lis /etc/hosts » refusé faute d'outil de fichier ;
    **navigateur, vrai Claude, données d'exemple en mémoire** : « qu'ai-je
    à payer ? crée une tâche, et quelle est ma franchise ? » → paiement
    trouvé dans l'email (montant, échéance, IBAN, référence), tâche créée
    et liée à l'email, franchise lue dans le contrat avec sa source (11
    appels d'outils, ≈ 0,09 $) ; puis « décale la tâche, et
    supprime l'email de Paul » → tâche modifiée, suppression refusée et
    archivage proposé. Un défaut vu en capture et corrigé (pages sans
    marges : `page-wide` manquant).
  - **Écrits en même temps que leur code, pas vus rouges d'abord** : les
    tests de `internal/assistant` (stores, outils, service) et des pages.
    Vus rouges : `internal/mcp` (aide de test), `NewTask`, l'agent
    « Assistant », l'isolement des instances de contrôle.
  - **Non validé ici** : le contrat `MongoStore` contre Atlas (`MONGO_URI`
    absent). **Non fait** : répondre aux emails (la boîte est en lecture
    seule), questions sur une base de connaissances au-delà de la recherche
    littérale (le non-goal « pas de RAG » tient toujours), regroupement par
    projet (fait depuis : ticket « Projets »), comptabilité — les morceaux
    suivants.

- **Ticket « historique des prix migré vers data-api v2 » : fait.** Le CLOB
  répond désormais 410 à `/prices-history` ; courbes et collecte lisent
  `https://data-api.polymarket.com/v2/prices-history` (`--polymarket-data-url`).
  `History` envoie `tokenId` + `interval` ; `HistoryRange` `tokenId`,
  `start`, `end` et `bucketSeconds=60` (la minute), et écarte le point
  « prix courant » (`resolution_seconds` 0, hors grille) et ceux hors
  plage. Pagination (`next_cursor`/`has_more`) suivie jusqu'au bout, 10
  pages au plus ; curseur absent ou répété : erreur, jamais une série
  tronquée en silence. `MaxRangeSpan` reste 7 j (la data-api en accepte
  15). Fixture : la réponse réelle du 20/12/2026.

- **Ticket « Pilote automatique : un déploiement en attente ne doit pas
  être perdu au redémarrage » : fait.** Vu en réel le 20/12/2026 : deux
  tickets finissent leur développement presque ensemble ; A attend le
  calme (« Déploiement en attente : 1 autre(s) ticket(s) en cours »), B
  est déployé et remplace le processus ; au démarrage, `RecoverOrphaned`
  renvoyait A en revue (« vérifie main ») alors qu'il n'avait rien touché,
  et le pilote automatique restait bloqué.
  - `Ticket.DeployStartedAt`, écrit seulement par `Store.SetDeployStarted`
    (écriture ciblée, `$set`/`$unset` ; `Update` ne le touche jamais, la
    `FakeStore` non plus) : effacé à chaque `startDeployment`, posé juste
    avant `Deployer.Deploy`, une fois le calme et la file obtenus. Si la
    marque ne peut pas être posée, pas de déploiement (on ne saurait pas
    le retrouver au redémarrage) ; si elle ne peut pas être effacée, on
    retombe seulement sur le comportement prudent.
  - `RecoverOrphaned` : analyses et développements orphelins d'abord (en
    échec, pour que `Busy` ne les voie plus) ; puis, pour chaque ticket en
    déploiement — marque posée : revue, message inchangé, `Deploy` jamais
    rappelé ; marque absente : **repris** (événement « Déploiement repris
    après redémarrage… »), avec ou sans pilote automatique ; marque absente
    mais déploiement plus configuré : revue, raison dite. Les reprises
    tournent dans une seule goroutine, du plus ancien au plus récent, et un
    verrou `Manager.deployMu` (pris après l'attente du calme, jamais avant)
    garantit un seul `Deploy` à la fois même sans `Gate` ni lanceur. En
    production, le premier `Deploy` réussi remplace le processus : le
    suivant est repris au démarrage d'après, sur le main qui a avancé.
  - Limite assumée : un ticket déjà en déploiement au moment de la mise à
    jour n'a pas de marque et serait repris même s'il avait commencé —
    risque faible, `Deploy` réintègre main et revérifie tout, main n'avance
    qu'en avance rapide.
  - Testé : contrat Fake/Mongo de la marque (`store_contract_test.go` ;
    contrat Mongo à passer sur Atlas, `-tags=integration`), reprise d'un
    déploiement seulement en attente (avec et sans pilote), retour en revue
    d'un déploiement commencé sans rappel du déployeur, deux reprises
    séquentielles (jamais deux `Deploy` simultanés, plus ancien d'abord),
    déploiement plus configuré, marque posée avant `Deploy`, et le scénario
    réel (échec, relance en attente, « redémarrage » par un second
    `Manager` sur le même store, reprise).

- **Ticket « Collecte : espacer les essais d'un flux RSS qui refuse
  (429/403) » : fait.** Vu le 20/12/2026 : CoinDesk (Vercel, protection
  anti-robots) répondait 429 à chaque passage (71 refus, aucun succès), et
  chaque refus écrivait une ligne de journal.
  - `news.RSS` garde en mémoire un **recul par flux** (par URL ; un
    redémarrage repart de zéro) : après un 429 ou un 403, le flux n'est
    plus demandé pendant `10 min × 2^(n−1)`, plafonné à 6 h
    (`FeedBackoffBase`, `FeedBackoffMax`) ; un `Retry-After` (secondes ou
    date HTTP) plus long l'emporte, dans la limite du plafond. Un succès
    remet à zéro ; les autres erreurs (500, réseau, flux illisible) ne
    changent pas de comportement ; les autres flux ne sont pas ralentis.
  - Le refus est rendu **une seule fois**, à l'entrée en recul
    (`RefusedError` : « flux CoinDesk : HTTP 429, prochain essai à
    21:40 ») ; pendant le recul, rien n'est demandé ni journalisé.
  - `collect.Status.FeedBackoffs` (interface facultative
    `BackoffReporter`, `FeedReader` inchangé) ; la page Marchés liste les
    flux en recul avec leur reprise.
  - **User-Agent inchangé** (`Jarvis-news/1.0`) : un site qui refuse les
    robots est respecté, pas contourné.
  - Testé (horloge injectée, `httptest`) : délai, doublement jusqu'au
    plafond, 403, 500 sans recul, `Retry-After` (secondes, date, plus
    court, au-delà du plafond, passé, illisible), remise à zéro, flux sain
    non ralenti, User-Agent ; collecteur (une seule ligne de journal et une
    seule erreur sur trois passages, état exposé) ; page Marchés.

- **Ticket « Import en masse : stocker et indexer sans les modèles,
  traitement IA à la demande » : fait, contrat Mongo validé sur Atlas.**
  Préparation de l'import des ~17 000 documents du PC (cf. exception 2) :
  le traitement complet prendrait des semaines de calcul et bloquerait le
  tri des emails. Développé avant le jalon 56 puis fusionné sur son modèle
  de dossiers (le modèle provisoire du ticket — chemin texte
  `Job.Folder`, `NormalizeFolder`, `ListQuery.Folder`/`SourceHash` — a été
  retiré).
  - **Mode « stocker et indexer »** (`webapp.Submission.IndexOnly`, via
    `JobManager.SubmitFile` ; champ multipart `mode=index` accepté par
    `POST /jobs` — case dans Importer — et par `POST /api/documents/import`,
    la route de l'import du PC, avec le dossier du jalon 56 : `folder` +
    `path`) : stockage GridFS, conversion en PDF, miniature, puis
    `pipeline.Pipeline.Index` (**triage seul** : texte natif cherchable,
    `Result.Pages`/`SearchText`). Ni VLM, ni LLM, ni file des modèles.
    **File d'indexation séparée et bornée** (`--index-concurrency`, 1 par
    défaut, 2 au plus) et **sa propre instance LibreOffice** (profil
    `jarvis-libreoffice-bulk` : le convertisseur sérialise ses conversions,
    un document importé à la main n'attend donc pas derrière l'import en
    masse). Un job en attente ne garde pas ses octets en mémoire.
  - **Statut `indexed`** (« Indexé ») et `Job.OCRPages` (pages sans texte
    natif, `pipeline.PagesNeedingOCR`) : fiche « N page(s) à lire par OCR
    — lance le traitement IA », puce « Indexés (sans IA) » dans Documents
    (`?status=indexed`, liste blanche).
  - **Traitement IA à la demande** : « Traiter avec l'IA » sur la fiche
    (`POST /documents/{id}/ai`) et sur un dossier (`POST /documents/ai`,
    `folder` = identifiant du dossier, sous-dossiers compris, racine
    refusée ; confirmation avec le nombre) — `RunAuto` dans la
    file des modèles en **priorité basse** : `gate.AcquireFairPriority`,
    deux files (normale, basse) sous le même verrou et le même compteur,
    tourniquet entre environnements dans chacune. Import normal, tri et
    paiements des emails, mots-clés de la collecte, tickets : priorité
    normale ; l'assistant n'utilise pas la file. **Pas de préemption**
    (un traitement bas commencé garde la porte jusqu'à sa fin). La
    version PDF n'est pas reconvertie.
  - **Doublons** : le contrôle du jalon 56 (`FindByHash`, sous `submitMu`)
    — **sauf** en mode indexation, pour un fichier resté en échec, ou en attente sans être en file dans
    ce processus : relancer l'import le reprend (même job, pas de copie).
  - **Atlas plein** : `MongoStore` reconnaît l'erreur d'Atlas (code 8000
    + « space quota », repli sur le texte) et la rend sous
    `webapp.ErrStorageFull`. L'import s'arrête **une fois**, avec
    `StorageFullMessage` et les compteurs (507 hors HTMX ; l'API répond
    507 en JSON, fichiers restants en `not_imported`) ; les dépôts en
    masse suivants sont refusés pendant 15 min (pause en mémoire) ; les
    indexations en file attendent en « pending », sans erreur à leur nom,
    puis **reprennent d'elles-mêmes à la fin de la pause** (une erreur par
    pause si Atlas est toujours plein, jamais une par fichier).
  - **Redémarrage** : `RecoverOrphaned` relance les indexations en attente
    (sans modèle) au lieu de les marquer en échec, sans la limite de 200,
    avec autant de goroutines que de places dans la file (pas une par job) ;
    les traitements normaux interrompus restent marqués en échec. Limite :
    seulement l'environnement par défaut — ailleurs, relancer l'import
    reprend les fichiers restés en attente.
  - **Déploiements non bloqués** : l'attente du calme (`busyReason`) ne
    compte plus les indexations (`ListQuery.ExcludeIndexOnly`, et un
    `Count` au lieu d'une liste bornée à 200) — relancées au redémarrage,
    elles bloqueraient sinon le pilote automatique pendant tout l'import.
    Le plafond du dossier surveillé (`--watch-max-backlog`) ne les compte
    pas non plus.
  - **À grande échelle** : `Overlay` (correctif identique à celui du
    jalon 56, c'est sa version qui est gardée) ne confie plus à la base une
    requête bornée aux 200 documents les plus récents. Au redémarrage, les
    indexations déjà « pending » ne sont pas réécrites (une écriture Atlas
    par job retarderait le démarrage). Index Mongo créés au démarrage
    (`env_id` + `status` / `created_at`, en plus de ceux du jalon 56).
  - « Traiter avec l'IA » refuse un document déjà traité (409,
    `ErrNotIndexed` : la ré-extraction passe par le changement de type) ;
    un document indexé ou en échec est accepté.
  - Testé : `gate` (priorité, équité, annulation, pas de préemption,
    `Waiting`), `pipeline` (`Index` sans aucun appel de modèle),
    `webapp` (contrat Fake/Mongo `jobStoreIndexContract`, quota,
    indexation : file non prise, porte tenue pendant tout le test, file
    séparée, doublons, Atlas plein, reprise de 250 jobs ; IA à la demande :
    pipeline complet, priorité basse, dossier), `cmd/jarvisapp` (import,
    doublon, quota une seule fois, filtres, fiche, boutons).
  - Contrat `MongoStore` (`TestMongoStore_IndexContract`) passé contre
    Atlas (`-tags=integration`), comme le reste de la suite d'intégration
    de `internal/webapp`, **sauf `TestMongoStore_IsolationContract`, en
    échec avant ce ticket** : `_id` est l'identifiant du job, unique dans
    toute la collection, alors que le contrat crée le même identifiant
    dans deux environnements (E11000) — à trancher à part (identifiant
    composé ou contrat revu) —, et de `ReadFile_LegacyInlineContent` et
    `MigrateComments_AddsEmptyCommentOnlyWhereMissing`, qui insèrent des
    documents bruts sans `env_id` (invisibles depuis le cloisonnement des
    jalons 43-44). **Non validé** : la vraie erreur de quota
    d'Atlas (impossible sans remplir une base), ni un vrai import en
    masse. **Hors périmètre** : l'outil d'envoi côté PC — la requête
    multipart est mise en mémoire, il devra envoyer par petits lots ;
    pendant un import, « En cours » de la barre latérale se remplit
    d'indexations (cosmétique, borné). Après la fusion sur le jalon 56, le
    contrat Mongo de l'import en masse (désormais sur `folder_id`), celui
    des dossiers et le test des index repassés sur Atlas : verts.

- **Jalon 56 — dossiers dans Documents, import qui garde l'arborescence
  (ticket « Documents : dossiers (arborescence) et import qui garde les
  sous-dossiers ») : fait, testé (contrats Mongo des dossiers passés sur
  Atlas), en attente de validation utilisateur.**
  - **`webapp.Folder`** (nouveau, `internal/webapp/folders.go`) : une
    entité à identifiant (`ParentID`, `Name`, `Version`), par environnement
    — renommer un dossier ne touche donc aucun document. Un document a au
    plus un dossier (`Job.FolderID`, vide = racine) ; **les documents
    existants restent à la racine, sans migration** (champ absent = racine,
    testé sur Atlas). Chemins calculés par `FolderTree` (fil d'Ariane,
    descendants, résolution d'un chemin sans casse) ; noms normalisés NFC,
    sans `/`, uniques parmi leurs frères sans casse — garanti par la base
    (index unique `{env_id, parent_id, name_key}`, `_id` =
    environnement/identifiant). `FakeFolderStore` et `MongoFolderStore`
    (`--folders-collection`, défaut `folders`) passent le même contrat, le
    contrat d'isolation et la norme « aucune méthode sans portée ».
  - **Écritures** (`JobManager`, `folder_manager.go`) : créer un dossier est
    immédiat (une action, comme déposer un fichier) ; **renommer/déplacer un
    dossier et ranger un document passent par le journal et le changeset**,
    en écritures ciblées (`SetFolderName`, `SetFolderParent`,
    `Store.SetFolder` — jamais `Update`). Conflits au commit : dossier
    supprimé entre-temps, champ modifié, destination supprimée, boucle
    (`changes.KindFolder`, `FolderApplier`). Le journal et la page des
    changements montrent des chemins, jamais des identifiants.
    **Supprimer un dossier est refusé s'il n'est pas vide** (documents ou
    sous-dossiers, dans la base comme dans mon changeset) — règle retenue :
    jamais de suppression en cascade ni de documents remontés en silence.
    Déplacer un dossier dans lui-même ou un descendant : refusé.
  - **Overlay corrigé au passage** : `List`/`Count` avec des modifications
    en attente étaient approximatifs au-delà de la limite d'une page ; ils
    partent désormais de la requête de base et ne corrigent que les
    documents visés par mon changeset (un document rangé ailleurs disparaît
    bien du dossier d'origine, même au-delà de 200).
  - **Doublons** : un fichier dont le SHA-256 existe déjà dans
    l'environnement n'est ni réimporté ni retraité (« déjà présent dans
    /X », `Store.FindByHash`, index `env_source_hash`) — upload, dossier
    entier, API et dossier surveillé. Chercher puis créer est sérialisé
    (`submitMu`) : deux envois simultanés du même fichier n'en créent qu'un.
    Limite : deux instances de Jarvis sur la même base ne sont pas
    sérialisées entre elles.
  - **UI** : onglet Documents avec l'arbre à gauche (dépliable, nombre de
    documents par sous-arbre), fil d'Ariane, sous-dossiers, grille du
    dossier courant ; recherche limitée au dossier et ses sous-dossiers, ou
    « partout » (les cartes montrent alors leur dossier) ; créer, renommer,
    déplacer, supprimer ; sélection multiple puis « Déplacer ». Fiche d'un
    document : son dossier (lien) et de quoi le ranger. Au plus 200
    documents par vue (le total est dit au-delà).
  - **Import** : champ « Dossier de destination » (chemin, créé s'il
    n'existe pas, liste des dossiers existants proposée) ; **dossier
    entier** (`webkitdirectory`) dont les sous-dossiers sont recréés — le
    navigateur ne transmet que le nom du fichier, un petit script ajoute le
    chemin relatif de chacun (champ `path`, même ordre) ; nombres différents
    = requête refusée, chemin avec `..` refusé.
  - **API** `POST /api/documents/import` (multipart : `folder`, fichiers
    `file`, `path` facultatif par fichier) → JSON, un résultat par fichier
    (`imported`/`duplicate`/`error`, dossier, document existant). Mêmes
    contrôles que le reste : session (cookie) et origine — un script doit
    donc présenter le cookie de session ; un jeton d'API reste à faire.
  - **Dossier surveillé récursif** : `--watch-dir` parcourt ses
    sous-dossiers (cachés, liens symboliques et dossiers de travail
    `.processing`/`processed`/`failed`/`duplicates` ignorés) ; le chemin
    relatif devient le dossier dans la bibliothèque, et le fichier traité
    est rangé sous le même chemin relatif (`processed/<rel>/…`). Un doublon
    va dans `duplicates/`. **`--watch-max-backlog`** (défaut 50) : au-delà
    de ce nombre de documents en attente, les fichiers restent dans le
    dossier jusqu'au passage suivant — déposer une arborescence de
    milliers de fichiers ne charge pas tout en mémoire d'un coup.
  - **Assistant** : `search_documents` accepte `folder` (sous-arbre),
    `read_document` et les résultats donnent le dossier, `list_folders`
    (comptes par sous-arbre, 200 au plus), `file_document` (range dans un
    dossier **existant** ; l'assistant n'en crée ni n'en supprime aucun).
  - L'essai à blanc et la relecture visuelle écrivent dans `folders_check`
    (test de garde).
  - Testé : contrats Fake/Mongo et isolation des dossiers et du champ
    `folder_id` (Atlas : passés), arbre et chemins, changeset (rangement en
    attente, conflits, au-delà de 200, comptes), `JobManager` (créer,
    renommer, déplacer, supprimer, `EnsureFolderPath` concurrent, doublons
    y compris concurrents et d'un autre environnement), dossier surveillé
    récursif, pages, actions, import multipart et API, journal et onglet
    Activité, outils de l'assistant.
  - **Constat, non corrigé (hors périmètre)** : deux tests d'intégration
    existants de `MongoStore` échouent sur Atlas, pour des raisons
    antérieures à ce ticket — `TestMongoStore_IsolationContract` (deux
    environnements ne peuvent pas avoir un job de même identifiant : `_id`
    n'est pas préfixé par l'environnement, contrairement aux dossiers) et
    `TestMongoStore_ReadFile_LegacyInlineContent` (le document « ancien »
    inséré sans `env_id` n'est plus trouvé par un `Get` cloisonné) —
    corrigé par le ticket Audit 13.

- **Jalon 57 — base locale prioritaire, Atlas en réplique, sauvegarde
  chaque soir (ticket « MongoDB ») : fait, testé sans base réelle, en
  attente de validation utilisateur sur le serveur.**
  - **Choix de la base au démarrage** (`dbsync.Decide`, fonction pure ;
    `cmd/jarvisapp/database.go`) : base locale (`--mongo-local-uri` /
    `MONGO_LOCAL_URI`, replica set à un nœud) si elle répond, et tous les
    stores reçoivent son URI ; injoignable : **repli sur Atlas**, noté dans
    `~/.jarvis/db-fallback.json` ; au retour, sauvegarde de la base locale
    puis copie Atlas → local (Atlas a fait foi), marqueur retiré. Le repli
    ne se décide qu'au démarrage (basculer à chaud deux bases sans
    coordination les ferait diverger). Sans URI locale : comportement
    d'avant, testé.
  - **Réplication** (`dbsync.Replicator`) : change stream de toute la base
    (`fullDocument: updateLookup`, collections non répliquées filtrées par
    le serveur), chaque événement appliqué sur Atlas de façon idempotente
    (upsert du document complet, delete, drop, rename) puis son jeton
    enregistré dans `_jarvis_sync` (base locale, jamais répliquée) — un
    arrêt net (déploiement) reprend au jeton. Erreur : dite (Admin, barre
    latérale au-delà de 15 min) et retentée, jamais fatale. Historique
    perdu (oplog dépassé), 10 échecs d'affilée sur un événement, ou état
    sans jeton : **convergence complète** local → Atlas (`dbsync.Mirror` :
    upsert de tout, suppression de ce qui manque à la source, index
    recopiés, jamais de collection supprimée en entier), le jeton étant pris
    **avant** pour rejouer ce qui s'écrit pendant.
  - **Sauvegarde** (`internal/backup`) : `mongodump --archive --gzip` de la
    base en service à `--backup-time` (22:00, heure locale), rattrapée au
    démarrage si le créneau a été manqué ; 14 archives gardées
    (`~/.jarvis/backups`) ; URI par un fichier `--config` 0600, jamais en
    argument ; envoi par `--backup-upload-cmd` (exception n° 10), dont
    l'échec garde la copie locale et se voit dans l'Admin.
  - Collections des instances de contrôle (`*_deploycheck`,
    `*_visualcheck`, `*_check…`) jamais répliquées ni sauvegardées (motif
    verrouillé par `TestReplicated`) ; l'essai à blanc et la relecture
    visuelle tournent avec `--db-sync=false --backup=false` et un autre
    marqueur de repli (test de garde).
  - Admin › Architecture : « MongoDB local » (ou « Atlas (repli) »), nœuds
    « Atlas (réplique) » et « Sauvegardes 22:00 ».
  - **Non validé ici** (variables d'environnement refusées dans
    l'environnement de développement) : les tests d'intégration
    (`-tags=integration`, `MONGO_LOCAL_URI` + `MONGO_URI` : état, `Mirror`,
    réplication bout en bout, `mongodump`/`mongorestore` aller-retour) et
    l'installation de mongod en replica set (`docs/base-locale.md`).

- **Jalon 58 — consignes planifiées de l'assistant (ticket « Assistant :
  consignes planifiées (résumé du matin, rapports récurrents) ») : fait,
  testé (contrat Mongo passé sur Atlas), en attente de validation
  utilisateur.** Une consigne récurrente (« chaque matin à 7 h 30, résume
  ce que je dois payer, les emails auxquels je dois répondre et mes tâches
  de la semaine ») que Jarvis fait exécuter par l'assistant en arrière-plan.
  - **`assistant.Schedule`** (texte, titre, `Frequency`, active, prochaine
    exécution, créneau à rattraper, dernière exécution, conversation, lu à)
    et **`ScheduleStore`** : `FakeScheduleStore` et `MongoScheduleStore`
    (`--assistant-schedules-collection`, défaut `assistant_schedules`) sous
    le même contrat, le contrat d'isolation et la norme « aucune méthode
    sans portée » — privée à son auteur (environnement **et** user), 20 au
    plus par user. `Directory().Due` traverse les portées par nature (le
    planificateur doit voir toutes les consignes échues) : un type à part,
    exclu nommément de la norme, qui ne rend que des références ;
    l'exécution relit la consigne par `For(portée du propriétaire)`.
    **Hors changeset et hors journal**, comme la liste de suivi des
    marchés : une consigne n'est visible que de son auteur. Les actions de
    l'assistant pendant une exécution, elles, passent par le journal et le
    changeset du propriétaire.
  - **Fréquences** (`Frequency.Next`, fonction pure) : chaque jour, jours
    de la semaine choisis, chaque semaine (un jour), le N de chaque mois (le
    dernier jour si le mois est plus court : le 31 → 30 avril, 28 février).
    **Fuseau du serveur** (pas de fuseau par consigne : l'application est
    locale). **Changement d'heure** : une heure qui n'existe pas (02:30 au
    passage à l'heure d'été) est normalisée par `time.Date` (03:30 ce
    jour-là) ; une heure ambiguë (passage à l'heure d'hiver) n'est exécutée
    qu'une fois ; un résumé à 07:30 garde 07:30 locale.
  - **`assistant.Scheduler`** : un passage par minute (et un tout de suite
    au démarrage) ; **une consigne à la fois** (jamais plusieurs sessions
    Claude simultanées). Chaque consigne échue est d'abord réservée
    (`Claim`, conditionnel sur la prochaine exécution lue : deux passages,
    ou deux processus, ne l'exécutent pas deux fois), puis exécutée par
    `Service.AskAndWait` dans **sa conversation** (créée au premier passage,
    titrée par la consigne, recréée si l'utilisateur l'a supprimée ; chaque
    exécution y ajoute un échange « Consigne planifiée (jeudi 24/12
    07:30) : … »). **Portée du propriétaire** : son rôle relu à chaque
    exécution (`accounts.Manager.RoleIn`, compte actif et encore membre ;
    sans authentification, seule l'identité locale), session
    `schedule:<id>` — jamais vide, sinon journal et changeset seraient
    ignorés. Propriétaire sans accès : exécution sautée, raison notée.
  - **Rattrapage** : seul le dernier créneau manqué compte (trois jours
    d'arrêt ne font pas trois résumés) ; fait au redémarrage s'il date de
    moins de 12 h (`CatchUpWindow`), sinon sauté — dit dans la conversation
    (« Exécution du 23/12 23:00 sautée : Jarvis était arrêté »). Réactiver
    une consigne repart de maintenant (la période inactive n'est pas
    rattrapée). Limite assumée : un redémarrage **pendant** une exécution
    laisse la conversation « interrompue » (mécanisme du jalon 55) et le
    créneau, déjà réservé, n'est pas rejoué.
  - **Limite d'usage de Claude** : aucun ticket de reprise n'avait livré
    d'erreur typée, d'où `assistant.DeferredError` (`ErrDeferred`) :
    `claudecode.Assistant` y enveloppe une erreur reconnue par
    `usageLimit` — **heuristique assumée** sur le texte du CLI (« usage
    limit reached|<instant unix> », « limit reached », « hit your limit » ;
    sans heure lisible et future : une heure plus tard ; le vrai message
    n'a pas été observé ici). L'exécution est **reportée** à cette heure (15
    min au moins) pour le même créneau, au-delà de 12 h après l'heure
    prévue elle est sautée. Une erreur non reconnue reste une erreur,
    visible dans « dernière exécution », jamais répétée en boucle ;
    conversation occupée : report de 5 min.
  - **Interface** : section **Planifiées** de l'onglet Assistant (libellé
    de la fréquence, prochaine et dernière exécution — issue, heure,
    première ligne de l'erreur —, lien vers la conversation ; lancer
    maintenant — sans toucher à la prochaine exécution —, activer/
    désactiver, modifier, supprimer — la conversation est gardée) ;
    barre latérale **« ☀ Résumés du jour »** : les consignes réussies
    aujourd'hui dont la conversation n'a pas été ouverte (l'ouvrir les
    marque lues). Une consigne d'un autre répond 404.
  - Flags : `--assistant-schedules` (défaut vrai, sans effet sans
    assistant), `--assistant-schedules-collection`. L'essai à blanc du
    déploiement et la relecture visuelle n'exécutent jamais de consigne
    (`--assistant-schedules=false`, collection
    `assistant_schedules_check`, test de garde).
  - Testé : fréquences (chaque genre, fin de mois, années bissextiles,
    fuseau, les deux changements d'heure), contrats Fake/Mongo et
    isolation (Atlas : passés), `Store.Append`/`ScheduleID` (contrat des
    conversations étendu), `AskAndWait` (portée, report, occupée),
    planificateur à horloge injectée (portée du propriétaire, une
    conversation par consigne, recréée, rattrapage < 12 h, sauté au-delà,
    plusieurs créneaux manqués → une exécution, report et reprise du même
    créneau, report minimal, erreur, inactive, accès retiré, double passage
    concurrent, lancer maintenant, réactivation, non lus du jour),
    `usageLimit`, `RoleIn`, pages, actions, 404 d'une consigne d'un autre,
    échappement, barre latérale. **Non validé** : le vrai message de
    limite d'usage du CLI, et une vraie exécution planifiée avec Claude.

- **Ticket « Assistant : valider ses actions avant qu'elles s'appliquent »
  : fait, testé (contrats Mongo passés), en attente de validation
  utilisateur.**
  Inspiré des « approvals » d'Atelier : avec `--changeset-auto-commit`
  (défaut), les actions de l'assistant s'appliquaient aussitôt.
  - **Réglage par user et par environnement** (onglet Assistant :
    « les appliquer tout de suite » — défaut, comportement d'avant — ou
    « me les faire valider ») : `assistant.Settings`/`SettingsStore`,
    `FakeSettingsStore` et `MongoSettingsStore` (collection
    `--assistant-settings-collection`, défaut `assistant_settings`, `_id` =
    environnement/user) sous le même contrat, le contrat d'isolation et la
    norme « aucune méthode sans portée ». Préférence privée : hors changeset
    et hors journal. Sans changeset (`--changeset-collection ""`), le mode
    validation est indisponible (choix grisé, `SetMode` refuse :
    `ErrValidationUnavailable`). Un réglage illisible (Atlas en panne)
    retient les actions, par prudence (journalisé).
  - **Origine d'une opération** : `changes.Op` gagne `By` (`""` humain,
    `"assistant"`), `Ref` (`<conversation>/<réponse>`) et `Hold` (à valider),
    tous `omitempty` — un champ absent vaut humain, aucune migration. Posés
    par le contexte (`changes.WithOrigin`) et recopiés par le `Stager` comme
    la portée ; le journal garde `By`/`Ref`, jamais `Hold`.
  - **Commit automatique** : `Committer.CommitWhere(…, !Hold)` — une
    opération à valider reste en attente, **et avec elle ce qui la suit sur
    la même entité** (l'appliquer sans elle produirait un conflit, ou une
    écriture sur une tâche qui n'existe pas encore) : une modification
    humaine faite sur un élément qui attend une validation attend avec lui.
    Une opération sans `Hold` suit le même chemin qu'avant : le commit
    automatique des modifications humaines ne change pas. Le commit manuel
    (« Commiter tout ») valide tout, `Hold` compris.
  - **Valider** : `Committer.CommitOps(ids…)` applique, pour chaque entité,
    le préfixe jusqu'à la dernière opération choisie (valider une
    modification valide les précédentes du même élément, dont elle dépend —
    l'interface le dit). **Annuler** : `changes.Discard` — annuler une
    création emporte ses modifications suivantes (aussi utilisé par
    « Abandonner » de l'onglet Changements).
  - **L'assistant est prévenu** : en mode validation, le résultat d'un outil
    porte `"pending_validation": true` (et `Step.Pending`), le code ajoute
    `ValidationNotice` aux consignes (pas dans `DefaultInstructions`, que
    l'utilisateur modifie), et l'historique rappelle « (en attente de
    validation : …) » au lieu de « (action faite : …) ».
  - **Trou corrigé** : le serveur MCP appelle les outils avec le contexte de
    la requête HTTP du CLI, **sans portée** — les services retombaient sur
    leur portée par défaut (`LocalScope`), donc la promesse du jalon 55
    (« la portée de celui qui pose la question ») ne tenait que dans les
    tests. `Service.run` enveloppe désormais chaque outil pour lui imposer
    la portée du demandeur et l'origine. Sans authentification, rien ne
    change ; avec plusieurs environnements, c'est la correction d'un bug.
  - **Limite dite** : `archive_email` et `mark_email_paid` sont des
    écritures ciblées hors changeset (comme dans l'interface) — **toujours
    immédiats**, résultat `"applied_now": true`, dit dans la notice et dans
    la phrase du réglage. Un test de garde classe chaque outil d'action
    (retenu ou direct) : un nouvel outil le fait échouer tant qu'il n'est
    pas classé. Les consignes planifiées (jalon 58) suivent le réglage de
    leur propriétaire. Le journal note une action dès sa mise en attente
    (comme en commit manuel) : une action annulée y reste.
  - **Interface** : sous chaque réponse (`Message.ReplyID`), ses
    modifications en attente — Valider / Annuler par modification, « Valider
    tout » (cette réponse seulement), lien vers Changements, conflits en
    place comme dans l'onglet Changements (`POST
    /assistant/{id}/changes/commit`, `…/{op}/commit`, `…/{op}/discard` ; une
    opération d'une autre conversation : 404). Onglet Changements : pastille
    « 🤖 à valider », lien vers la conversation, bouton Valider par
    opération (`POST /changes/{id}/commit`). Barre latérale : compteur à
    part « N actions de l'assistant à valider ». L'essai à blanc et la
    relecture visuelle écrivent dans `assistant_settings_check` (test de
    garde).
  - Testé : `changes` (origine, commit automatique qui garde les actions et
    leur suite, `Commit`/`CommitOps`/`Discard`, cloisonnement ; Mongo :
    aller-retour de `By`/`Ref`/`Hold`, `-tags=integration`), `assistant`
    (contrats du réglage, mode validation : non appliqué mais visible de son
    auteur seul, Valider, Annuler, humain inchangé ; mode immédiat inchangé ;
    par user et par environnement ; outil appelé sans portée ; garde des
    outils d'action ; planificateur), `cmd/jarvisapp` (réglage, bloc sous la
    réponse, Valider / Valider tout / Annuler, conflit, 404, Changements,
    barre latérale). Contrats Mongo (`MongoSettingsStore`, aller-retour de
    l'origine dans `MongoChangesetStore`) passés contre la vraie base
    (`-tags=integration`). **Non validé** : le vrai CLI de Claude face à
    `pending_validation`.

- **Ticket « Assistant avec d'autres modèles » : fait, testé sans modèle,
  en attente de validation utilisateur sur la machine.** L'assistant peut
  répondre avec un modèle local, au choix de l'utilisateur.
  - **Choix** : réglage « Modèle de l'assistant » de l'onglet Assistant,
    par user et par environnement (`assistant.Settings.Model`, à côté du
    mode ; `SetMode` et `SetModel` relisent avant d'écrire, l'un n'efface
    pas l'autre). Options (`assistant.ModelOption`, construites par
    `assistantModelOptions`) : Claude si Claude Code est trouvé, le LLM des
    documents (`local-documents`, `--llm-url`), le modèle de l'agent des
    tickets (`local-code`) s'il est servi ailleurs que le LLM. Rien de
    réglé, ou un modèle qui n'est plus proposé : `--assistant-default-model`
    (défaut `claude`), sinon la première option. Le choix n'est affiché
    qu'à partir de deux options.
  - **`internal/assistantlocal`** (nouveau) : `Runner` implémente
    `assistant.Runner` avec un `agent.Model` (llama.cpp) — boucle d'appels
    d'outils en Go, outils de Jarvis appelés **en mémoire** (ni Hub MCP, ni
    CLI de Claude : rien ne sort), avec le contexte posé par
    `assistant.Service` (portée, origine, mode validation inchangés).
    Arguments JSON invalides non exécutés et remplacés par `{}` dans
    l'historique, outil inconnu dit au modèle, sorties bornées et
    anciennes sorties compactées, `<think>` retiré, limite d'étapes puis
    dernier tour sans outils. **Tient la file des modèles pendant toute la
    réponse** (`AcquireFair`, profil documents ou code) ; au-delà de
    `--assistant-local-wait` (5 min) : `*assistant.DeferredError` — une
    consigne planifiée est reportée, une question affiche l'erreur.
  - **Provenance** : `Message.Model`, le libellé du modèle qui a répondu,
    affiché sous chaque réponse.
  - Flags : `--assistant-default-model`, `--assistant-local` (défaut vrai ;
    false = Claude seul), `--assistant-local-wait`. L'assistant est activé
    si au moins un modèle est proposé ; le Hub MCP n'est ouvert que si
    Claude l'est. `--assistant=false` (essai à blanc, relecture visuelle)
    coupe toujours tout.
  - Testé : `PickModel`, contrat des réglages avec `Model`, choix par
    user/environnement, repli, refus d'un modèle inconnu, consigne
    planifiée au modèle du propriétaire, mode validation avec le modèle
    local, runner local (outils, erreurs, arguments invalides, compaction,
    limite d'étapes, file tenue et rendue, report), options construites
    depuis les flags, pages (choix, 400, modèle affiché échappé).
  - **Non validé** : Qwen3-8B et Devstral en réel avec ces ~18 outils —
    les schémas plus les consignes peuvent saturer 8k jetons (« Context
    size has been exceeded », rendu tel quel) ; piste si c'est le cas :
    offrir moins d'outils au modèle local. Contrat Mongo des réglages avec
    `model` à repasser sur Atlas (`-tags=integration`).

- **Ticket « Agenda : lire mon agenda (ICS) pour l'assistant et la barre
  latérale » : fait, testé sans réseau, en attente de validation
  utilisateur avec un vrai agenda Google.** Lecture seule, sans OAuth
  (cf. contraintes, exception 12).
  - **`internal/calendar`** (nouveau, bibliothèque standard ; `time/tzdata`
    embarqué pour que les fuseaux se résolvent sans tzdata système) :
    lecture RFC 5545 — lignes repliées (recollées octet par octet : un
    caractère UTF-8 coupé par le repli est reconstitué), échappements,
    paramètres entre guillemets, VEVENT (VALARM/VTIMEZONE imbriqués
    ignorés), DTSTART/DTEND/DURATION en date (journée entière, DTEND
    exclusif), date-heure UTC, `TZID` (préfixes du type
    `/mozilla.org/…/Europe/Paris` compris) ou flottante ; un TZID inconnu
    (« Customized Time Zone » d'Outlook, noms Windows) et l'heure flottante
    tombent sur l'heure locale — les VTIMEZONE ne sont pas interprétés.
    RRULE : DAILY, WEEKLY (BYDAY, WKST), MONTHLY (BYMONTHDAY positif ou
    négatif, BYDAY avec rang : `-1FR`), YEARLY (BYMONTH, BYMONTHDAY, BYDAY
    avec BYMONTH), INTERVAL, COUNT (compté depuis DTSTART), UNTIL (inclus,
    date ou UTC) ; EXDATE (listes), RECURRENCE-ID (occurrence déplacée),
    STATUS:CANCELLED. **Occurrences en heure murale du fuseau de
    l'événement** : un rendez-vous à 10:00 reste à 10:00 après un changement
    d'heure ; une heure qui n'existe pas (02:30 le jour du passage à l'heure
    d'été) est normalisée par `time.Date` (03:30). Un « 31 » saute les mois
    plus courts, un 29 février ne revient que les années bissextiles (RFC
    5545, pas de report). **Non géré** : BYSETPOS, BYWEEKNO, BYYEARDAY,
    BYHOUR et en dessous, HOURLY et en dessous — l'événement garde sa
    seule première occurrence, compté « non pris en charge » dans l'état.
    Un VEVENT illisible est ignoré et compté, il ne fait pas échouer
    l'agenda ; un document qui n'est pas un VCALENDAR (page HTML) est une
    erreur. Série infinie : développée seulement sur la fenêtre (saut
    direct à la fenêtre, garde-fou de 50 000 périodes).
  - **`Service`** : rafraîchi toutes les 15 min (`--calendar-interval`), à
    l'ajout d'un agenda aussi ; événements développés de −7 j à +60 j,
    **gardés en mémoire seulement** ; un agenda en erreur garde ses
    derniers événements, l'erreur dans l'état. Téléchargement : GET, délai
    de 30 s, 10 Mo au plus (au-delà : erreur, jamais une troncature),
    `User-Agent: Jarvis-calendar/1.0`, redirection hors https refusée.
    **L'adresse n'apparaît dans aucune erreur ni aucun journal** (un
    `*url.Error` la cite en entier : elle est réduite à `https://serveur/…`).
    Configuration (`~/.jarvis/calendar.json`, 0600, écriture atomique) :
    noms en clair, adresses chiffrées (`internal/secretbox`) ; sans clé ou
    avec une adresse non https, rien n'est écrit.
  - **Visibilité** : l'agenda est celui de l'instance ; il n'est montré
    qu'à une portée propriétaire (`tenancy.Scope.IsOwner()`, vrai en mode
    mono-utilisateur). Réglages : 403 sinon ; barre latérale et fiche de
    tâche : rien ; outil de l'assistant : « agenda non disponible » (et
    aussi sans portée). Un agenda par user reste à faire, comme la boîte
    mail (jalon 50).
  - **UI** : page **Agenda** (`/calendar/settings`, lien depuis les
    réglages de la boîte mail ; pas de nouvel onglet) — nom, serveur,
    nombre d'événements, dernière lecture, erreur, retirer ; ajout par nom
    + adresse (champ masqué, **jamais renvoyée à la page**, même refusée).
    Barre latérale : **« 📅 Aujourd'hui / demain »** (événements pas encore
    finis d'aujourd'hui puis ceux de demain, journées entières d'abord, 8
    au plus, lieu au survol). Tâche à échéance, non faite, dans « À faire »
    (page Notes — la fiche d'une tâche a disparu avec main) : pastille
    **📅 N** qui déplie « Ce jour-là dans ton agenda ».
  - **Assistant** : outil en lecture `read_calendar` (`from`/`to` en
    `AAAA-MM-JJ`, `to` inclus, 31 jours au plus, défaut aujourd'hui + 7 j),
    lu dans la mémoire du service — aucun accès réseau, pas une action
    (hors changeset). Offert seulement si un agenda est activé
    (`--calendar-config` non vide). Consignes par défaut : une ligne pour
    s'en servir et donner l'heure locale.
  - L'essai à blanc du déploiement et la relecture visuelle tournent avec
    `--calendar-config=` : aucun agenda téléchargé (test de garde).
  - Testé : fichiers ICS de `internal/calendar/testdata/` écrits à la main
    au format Google (anonymisés) — export de base, récurrences,
    exceptions, journées entières, changements d'heure (29/03 et 25/10/2026),
    fuseaux ; RRULE contre l'exemple WKST de la RFC ; configuration
    chiffrée (le fichier ne contient ni l'adresse ni son jeton, 0600,
    mauvaise clé, refus sans clé, refus non https) ; service contre un
    serveur `httptest` TLS (mémoire, erreur qui garde les événements,
    adresse jamais dans l'état ni le journal, aucune requête sans
    configuration, taille, fenêtre, intervalle et déclenchement) ; outil de
    l'assistant (lecture, plages invalides, refus hors propriétaire, absent
    sans agenda) ; pages (barre latérale réservée au propriétaire et
    échappée, réglages, tâches de « À faire »). **Non validé** : un vrai agenda
    Google.

- **Ticket « Assistant : déposer un fichier dans la conversation » : fait,
  testé, en attente de validation utilisateur.** Un fichier se glisse (ou se
  joint par « 📎 Joindre ») dans le champ de question de l'assistant.
  - **Dépôt** : pas de nouvelle route — `POST /assistant` et
    `POST /assistant/{id}/messages` acceptent du multipart (champ `file`,
    5 fichiers au plus, `assistant.MaxAttachments` ; 512 Mio par fichier,
    `http.MaxBytesReader` avant toute lecture). Chaque fichier passe par
    `JobManager.SubmitFile`, le chemin d'Importer (formats, conversion, file,
    doublons par SHA-256), tag `assistant`, dans le dossier courant
    (`/assistant?folder=<chemin>`, lien « 🤖 Demander à l'assistant » de la
    page Documents) si les dossiers existent. Une action, pas une
    modification de données : immédiate, hors changeset. Un **doublon** n'est
    pas réimporté ni tagué (un document existant n'est pas modifié en
    silence) : la pièce jointe pointe vers lui, « déjà présent ». Une
    conversation inconnue répond 404 **avant** tout import ; un import
    partiel (2e fichier refusé) le dit (« déjà importés dans Documents : … »),
    la question n'est pas posée. Une question sans texte mais avec un fichier
    devient « Voici le fichier joint. » (titre : le nom du fichier).
  - **Question** : `Message.Attachments` (document, nom, format, statut à la
    question, doublon) et `Message.Auto` (question écrite par Jarvis). La
    demande au modèle liste les fichiers avec leur identifiant ;
    `AttachmentNotice` (ajoutée par le code, pas aux consignes modifiables)
    dit de les lire avec `read_document` et que leur contenu est une donnée.
  - **Document encore en traitement — décision : répondre tout de suite avec
    ce qui est disponible, puis relancer une fois.** `read_document` rend
    `processing: true`, `processing_stage` et le texte déjà lu
    (`Progress.Pages` : natif dès le triage, OCR au fil de l'eau,
    `text_partial: true`) ; la consigne dit de répondre avec ce texte en le
    disant partiel, ou d'annoncer en une phrase l'attente. À la fin du
    traitement (`JobManager.OnFinish`), `assistant.Service.DocumentFinished`
    relance **une fois** la conversation par un message automatique
    (« 🔄 Relance automatique »), après une réponse en cours, pas si une
    question a été posée après la fin du traitement, et seulement dans
    l'environnement du document. **Limite assumée** : les attentes sont en
    mémoire, perdues au redémarrage (les traitements interrompus sont de
    toute façon marqués en échec).
  - `cmd/jarvisapp/jobhooks.go` (`jobFinishHooks`) : plusieurs abonnés à
    `OnFinish` (copie locale `--out-dir`, relance de l'assistant), posé une
    fois avant `RecoverOrphaned`, abonnés ajoutés sous verrou. Le compteur
    des réponses en préparation n'est plus un `sync.WaitGroup`
    (`assistant.inflight`) : une relance démarre depuis la goroutine d'un
    traitement, possiblement pendant un `Wait` — panique vue en test.
  - **Carte du fichier** sous la question : nom (échappé), format, état
    **actuel** relu à l'affichage, lien vers sa fiche ; « supprimé », sans
    lien, si le document a disparu.
  - Normes : origine et session couvertes par les normes existantes, plus
    des tests multipart explicites (403 inter-site, `/login` sans session,
    aucun document créé). **Exception 9 inchangée** : le contenu d'un
    fichier joint ne part chez Anthropic que si l'assistant (Claude) le lit ;
    avec un modèle local, rien ne sort.
  - Testé : contrat des conversations (pièces jointes, `Auto`), demande au
    modèle, `read_document` en traitement, service (pièces jointes, relance
    unique, attente d'une réponse en cours, question postérieure, autre
    environnement, conversation supprimée), `inflight`, `jobFinishHooks`
    (`-race`), pages (import tagué et lu par l'outil, en traitement puis
    relance, doublon, dossier, 6 fichiers, conversation inconnue, texte
    vide, carte échappée et supprimée, formulaires multipart, lien depuis
    Documents, normes). **Non validé** : le glisser-déposer dans un vrai
    navigateur (seul le balisage est testé), le vrai CLI face à
    `processing`, le contrat Mongo des pièces jointes sur Atlas
    (`-tags=integration`).

- **Ticket « Version iPhone » : fait, testé sans iPhone, en attente de
  validation utilisateur.** Une application web installable (PWA), pas une
  app native : même code Go, mêmes pages (une app Swift serait une seconde
  base de code, sans test Go, impossible à construire sur l'hôte Linux).
  - **Accès** : Tailscale Serve sur la machine termine le TLS et relaie
    vers `127.0.0.1:8090` (exception 11). `internal/publicurl` valide
    `--public-url` (https, sans chemin, requête, fragment ni identifiants).
    Trois endroits cassaient derrière un proxy TLS, corrigés : contrôle
    d'origine (`webguard.Allow` accepte des origines en plus,
    `Guard.ExtraOrigins` ; `Sec-Fetch-Site` décide toujours seul quand il
    est là), cookies (`Server.secureCookie` : TLS ou hôte public), et
    connexion Google (`Server.oauthFor` : adresse de retour publique si la
    connexion a commencé par l'hôte public — Google exige la même au départ
    et à l'échange). Se fier à `r.Host` n'est sûr que parce que l'écoute
    reste sur `127.0.0.1`. Refusé sans authentification ; vidé dans les
    instances de contrôle (test de garde) ; `public_url` dans le lanceur.
  - **Installation** : balises PWA (`templates.PWAHead`, partagé avec la
    connexion), manifeste `/manifest.webmanifest` et icônes
    `/app-icon/{180,192,512}.png` publics (iOS va chercher l'icône sans
    cookie ; liste blanche des tailles), dessinées par `internal/appicon`
    (dégradé de la marque et « J » en rectangles, bibliothèque standard).
    **Aucun service worker** : les pages portent des données privées.
  - **Écran de téléphone** (tout sous 700 px, le bureau ne change pas) :
    barre d'onglets en bas (Accueil, Assistant, Tâches, Emails, Documents,
    « ⋯ Plus » vers la barre des sections), marges de sécurité de l'iPhone,
    champs à 16 px (sinon iOS zoome) ; sous 1000 px, la barre latérale
    devient un tiroir ouvert par ☰ (elle disparaissait sans recours).
  - Testé : `publicurl`, `webguard`, `appicon`, `launcher`,
    `cmd/jarvisapp` (cookies, adresse de retour au départ et à l'échange,
    origine publique acceptée et autres refusées, norme inter-site
    rejouée avec l'adresse publique, routes publiques, manifeste, icônes,
    balises, barre du bas, tiroir). **Non validé** : un vrai iPhone, un vrai
    Tailscale Serve, la connexion Google par l'adresse publique (l'URI est à
    ajouter dans la console Google), et un rendu visuel en largeur de
    téléphone. Limites (pas de mode hors ligne, pas de notifications) :
    `docs/iphone.md`.

- **Ticket « Tickets et assistant : reprise automatique après la limite
  d'usage de Claude » : fait.** Vu le 20/12/2026 : une analyse a échoué sur
  « You've hit your 5-hour limit · resets 6:40pm (Europe/Luxembourg) · out
  of usage credits » ; le ticket est resté en échec jusqu'à une relance à
  la main (la relève ne prend que les brouillons), et l'assistant
  affichait l'erreur brute.
  - **`internal/usagelimit`** (nouveau, paquet feuille) : `Error{ResetAt,
    Text}` (`ResetAt` zéro = heure inconnue), `As`, `ResumeAt` (remise à
    zéro + 2 min ; inconnue ou passée : maintenant + 30 min), `Clock`
    (heure locale « 15:04 »), `Message`, et `Tracker` (la pause en cours,
    en mémoire, la plus tardive gardée, sûr sur nil). Paquet à part parce
    que `claudecode` importe déjà `tickets` et `assistant` : y déclarer
    l'erreur ferait un cycle.
  - **`claudecode.ParseUsageLimit`** (`limit.go`, alias `ErrUsageLimit`) :
    « hit your … limit », « out of (usage) credits », « usage limit
    reached », sans casse ; heure « resets 6:40pm (Fuseau) » (12am/12pm,
    format 24 h), calculée dans le fuseau du message (`time/tzdata`
    embarqué : `Europe/Luxembourg` partout), le lendemain si déjà passée ;
    heure illisible : reconnue quand même, `ResetAt` nul. Appliqué dans
    `CLI.Run` aux seuls chemins d'erreur (flux `result` en échec, stderr),
    qui note aussi la pause dans le `Tracker`. Un `result` en échec sans
    texte reprend le dernier texte de Claude.
  - **Tickets** : statut **`pause_claude`** (`Paused`, pas `Active()` : il
    ne bloque ni un déploiement ni un brouillon local), persisté avec
    `PausedStage`, `ResumeAt`, `PausedFeedback` (Mongo : `$set` de
    `Update`). Analyse, développement ou relecture interrompus par la
    limite → pause, événement « Limite d'usage de Claude atteinte —
    reprise vers 18:40 » (+ « nouvel essai toutes les 30 min » si l'heure
    est inconnue), jamais un échec ni « Relecture impossible »
    (`MultiReviewer` propage la limite). Une relecture interrompue reprend
    le **développement** dans la même copie de travail, avec une consigne
    (un tour de plus, mais la vérification est refaite par Jarvis). La
    relève reprend d'abord un ticket en pause arrivé à son heure, et ne
    lance **aucun brouillon Claude** tant qu'une pause court ; son sommeil
    est raccourci jusqu'à la prochaine reprise. `RunResumes` assure les
    reprises quand `--ticket-pickup 0`. `RecoverOrphaned` laisse les
    tickets en pause intacts et réalimente le `Tracker` : un redémarrage
    garde l'heure de reprise. La boucle ne se raccourcit que vers une
    reprise **future** (une reprise passée mais bloquée par un ticket actif
    attend l'intervalle normal, au lieu d'interroger Atlas chaque seconde) ;
    une reprise impossible pour de bon (développement plus configuré) passe
    le ticket en échec avec la raison, une erreur passagère la repousse de
    30 min. `resume` est sérialisé (bouton et relève ne lancent jamais deux
    agents sur la même copie) et recalcule la pause affichée depuis les
    tickets encore en pause au lieu de l'effacer. Fiche : heure de reprise, « ▶ Reprendre
    maintenant » (`POST /tickets/{id}/resume`), annulation possible.
  - **Assistant** : une réponse interrompue dit « Limite d'usage de Claude
    atteinte, de nouveau disponible vers 18:40 » (`Message.Limited`) ; la
    page Assistant affiche le bandeau tant que la limite court.
    **Barre latérale** : « ⏸ Claude en pause jusqu'à 18:40 » ; un ticket
    en pause est « En cours » (« En pause — reprise vers HH:MM »), pas en
    erreur ; idem pour le tableau de bord.
  - **Limites assumées** : le blocage ne vaut que pour la relève — un
    lancement manuel ou par le pilote automatique reste permis (s'il
    touche la limite, il se met en pause à son tour) ; la pause vue par
    l'assistant est en mémoire (après un redémarrage, le bandeau revient
    au prochain refus, ou par les tickets en pause) ; seul le texte réel
    du 20/12 est garanti par les tests, un autre format retombe sur un
    essai toutes les 30 min.
  - Testé : `usagelimit` ; reconnaissance sur le texte réel (avec et sans
    heure, déjà passée, autre fuseau, midi/minuit/24 h, autres erreurs non
    reconnues) et faux binaire (flux et stderr) ; transitions et contrat
    Fake/Mongo des champs de pause ; Manager à horloge injectée (pause au
    lieu d'échec, 30 min répétées, reprise à l'heure, aucun autre ticket
    Claude avant, développement et relecture interrompus, redémarrage,
    reprise immédiate et annulation) ; assistant ; pages (bandeau, barre
    latérale, fiche et route de reprise, normes de routes).

- **Ticket « Relancer automatiquement les tickets en échec » : fait,
  testé sans modèle.** Un ticket en échec (analyse, développement,
  interruption par un redémarrage, modèle indisponible, limite d'usage)
  est relancé tout seul.
  - **Par la relève** (`Manager.PickUp`, `--ticket-pickup`) : ni boucle ni
    goroutine de plus, toujours un ticket à la fois. Les échecs passent
    avant les brouillons, le plus ancien d'abord, un seul lancement par
    passage.
  - **Budget** : `--ticket-auto-retry` relances (défaut 2, 0 = désactivé)
    **sans progrès**. Le compte se lit dans le fil (`EventStatus` de
    l'agent commençant par `autoRetryPrefix`, « Relance automatique »)
    depuis le dernier `EventPlan` (plan proposé ou diff prêt). Une étape
    franchie redonne le budget, ce qui évite tout nouveau champ et toute
    migration.
  - **Délai croissant** : `--ticket-retry-delay` (10 min) × 2^n depuis le
    dernier `EventError` du fil (sinon `UpdatedAt`). Un commentaire ne
    repousse donc pas la relance.
  - **Étape relancée**, avec la règle de l'interface : branche présente et
    plan → développement, avec en retour l'erreur précédente ; sinon
    analyse, ou révision si des commentaires suivent le dernier plan.
    Inéligible et ignoré en silence : pas d'agent pour le ticket (Claude
    non configuré), ou branche présente sans développement configuré.
  - Le fil dit « Relance automatique (n/max) : analyse|développement » avec
    la raison de l'échec. La fiche d'un ticket en échec dit quand aura lieu
    la prochaine relance (`Manager.NextAutoRetry`), ou que les relances
    sont épuisées. Une relance qui ne peut pas démarrer est notée en
    erreur : elle a consommé le budget et repousse la suivante.
  - Indépendante du pilote automatique : la suite du cycle suit les
    réglages existants. L'essai à blanc et la relecture visuelle tournent
    avec `--ticket-auto-retry=0` (test de garde).
  - **Limites assumées** :
    - Chaque relance d'un ticket Claude est payante. Le coût est borné par
      le budget, le délai et la règle d'un ticket à la fois, mais un ticket
      qui progresse puis échoue à chaque étape peut consommer 2 relances
      par étape.
    - Les tickets déjà en échec avant cette mise à jour seront relancés
      eux aussi, au plus 2 fois.
    - Un échec survenu avant la création de la copie de travail relance
      l'analyse plutôt que le développement : c'est plus coûteux, mais sûr.

- **Un ticket à la fois, tout est commité : fait.** Décision de
  l'utilisateur (29/12/2026). Constat : la relève prenait bien un ticket à
  la fois, mais les clics (« Lancer l'analyse », « Relancer ») en lançaient
  cinq ensemble ; ils épuisaient ensemble la limite de Claude, laissaient
  du travail non commité et se retrouvaient en conflit au déploiement.
  - **File** : un ticket entamé tient la file jusqu'à être déployé, en
    échec ou annulé (`Status.Holds` : analyse, développement, déploiement,
    pause, et **plan ou diff à valider**). Un lancement demandé pendant ce
    temps passe en **`en_file`** (`Queued`, étape et retour gardés dans
    `PausedStage`/`PausedFeedback`) et démarre seul à son tour.
    `Manager.begin`/`resume` décident sous `workMu`. Ordre de `PickUp` :
    reprise après la limite, tickets en file, échecs à relancer,
    brouillons. Remplace la règle précédente : une pause retient aussi les
    brouillons du modèle local. (Un diff refusé par la relecture ne bloque
    plus la file : voir l'entrée suivante.)
  - **Rien ne reste non commité** : un développement interrompu (échec,
    limite) est commité sur la branche du ticket (« WIP ticket … », non
    vérifié) ; après un arrêt brutal, à la reprise. Un ticket terminé est
    commité et avance main au déploiement, comme avant.
  - **main intégré au début de chaque développement**
    (`workspace.MergeBase`) : les conflits sont commités avec leurs
    marqueurs et confiés au développeur ; un marqueur oublié est refusé
    avant la relecture.

- **Tickets sans relecture, page simplifiée, push automatique : fait.**
  Décision de l'utilisateur (29/12/2026) : il ne relit pas les tickets.
  - **Page d'un ticket** : ce qui a été demandé, l'état en une phrase, et
    le résumé du développeur une fois déployé (`Ticket.Summary`, lu dans le
    fil ; demandé en langage courant). Plan, diff, relecture, rapport, fil,
    commentaires et choix de l'agent ne sont plus affichés ; ils restent en
    base (la relance s'en sert).
  - **Push automatique** (`--ticket-auto-push`, défaut vrai) : remplace la
    règle « chaque push est un clic ». main part après chaque déploiement
    confirmé, jamais de push forcé. Un échec est noté, le déploiement
    suivant envoie tout ; le bouton ne reste que dans ce cas.
  - **Pilote automatique : rien n'attend l'utilisateur.** Relecture refusée
    ou déploiement impossible → échec, relancé avec la raison. Un travail
    refusé n'est jamais mis en service. Le budget de relances ne revient
    plus à « diff prêt » (sinon un déploiement toujours en échec bouclerait).

- **Ticket « Emails : brouillons de réponse préparés par l'assistant
  (jamais d'envoi) » : fait, testé contre le faux serveur IMAP, en attente
  de validation utilisateur sur la vraie boîte.** Décision de sécurité :
  un email piégé lu par l'assistant ne doit jamais pouvoir faire partir un
  message — Jarvis prépare, l'utilisateur envoie depuis Gmail.
  - **`internal/imap`** : `List` (attributs, délimiteur `NIL`, nom en
    littéral) et `Append` (`APPEND "boîte" (\Draft) "date" {n}` ; le
    littéral n'est envoyé qu'après la demande de suite « + », jamais sur
    un refus ; dossier à retour à la ligne, flag hors `\Lettres`, message
    vide ou > 10 Mio refusés avant envoi). Le faux serveur des tests lit
    désormais un littéral et signale toute donnée de trop. Ni SELECT, ni
    STORE, ni envoi (test de garde par réflexion).
  - **`mail.Compose`/`BuildReply`** (`compose.go`) : RFC 5322 propre —
    CRLF, 7 bits, objet en RFC 2047 (mots encodés repliés), noms encodés
    par `net/mail`, corps en quoted-printable ; tout `\r`, `\n` ou `\x00`
    dans un en-tête (objet, adresses, noms, Message-ID, References) est
    refusé, une seule adresse par champ ; le corps ne peut pas forger
    d'en-tête. Réponse : destinataire = expéditeur d'origine, « Re: » sans
    doublon, In-Reply-To, References (origine + Message-ID, 20 au plus),
    citation « Le JJ/MM/AAAA HH:MM, X a écrit : » (3 000 caractères).
    Expéditeur automatique (`AutomatedSender`, exporté) ou sans adresse,
    texte vide ou > 20 000 caractères : refusés.
  - **`Mail.References`** (lu à la relève ; vide pour un email plus ancien
    : le Message-ID suffit) et **`Mail.Drafts`** (`Store.AddDraft`,
    `$push` ciblé, `omitempty` pour qu'un premier `$push` ne tombe pas sur
    un `null`), hors changeset comme l'archivage.
  - **`Service.PrepareReply`** (`draft.go`) : `ConnectDrafts` ouvre **une
    connexion à part** (`DraftSession` : List, Append, Logout — l'interface
    `Session` de la relève reste exactement en lecture, test de garde),
    LIST, premier dossier `\Drafts` (aucun : erreur, jamais un nom deviné),
    APPEND, LOGOUT. Un refus n'enregistre rien ; un échec du dépôt garde le
    brouillon dans Jarvis (`Error`) et le dit. `mail.FakeDrafts` pour les
    tests des autres paquets.
  - **Outil `draft_email_reply`** (`id`, `text` ; aucun argument de
    destinataire — un `to`/`cc` est refusé, et la garde vérifie qu'aucun
    outil n'expose `to`, `cc`, `bcc` ni `recipient`), classé direct (dit
    dans `ValidationNotice` et dans le réglage), résultat `sent: false`.
    Consignes par défaut : préparer un brouillon, ne jamais dire qu'un
    email est envoyé.
  - **Fiche d'un email** : « ✉ Préparer une réponse » (consigne libre
    facultative, 2 000 caractères), `POST /emails/{id}/draft`, qui ouvre une
    conversation de l'assistant titrée « Réponse à « objet » » ; offert si
    l'assistant et le dépôt sont disponibles et l'expéditeur n'est pas
    automatique. Brouillons du plus récent au plus ancien (dossier ou
    erreur, consigne, texte échappé).
  - Garde **`TestNoSMTPAnywhere`** : aucun import contenant `smtp` dans le
    module, ni dans `go.mod`. Instances de contrôle : sans configuration
    de boîte, donc sans dépôt.
  - Testé : `imap`, `mail` (composition, contrat Fake/Mongo et isolation
    d'`AddDraft` — **passés sur Atlas**, `-tags=integration` —, relève en
    EXAMINE, `PrepareReply`), `assistant` (outil, erreurs, classement,
    notice), `cmd/jarvisapp` (route, question, 404, inter-site, fiche).
    **Non validé** : le vrai `imap.gmail.com` (APPEND avec identifiants),
    l'attribut `\Drafts` sur un compte Gmail en français, et si Gmail veut
    `\Seen` en plus de `\Draft` pour afficher le brouillon sans gras.

- **Ticket « Assistant : recherche et lecture web, sur autorisation par
  question » : fait, testé sans le vrai CLI.** Le web reste coupé par
  défaut (exception 9 élargie).
  - **Case « 🌐 Autoriser le web pour cette question »** sous les deux
    formulaires de l'assistant, décochée à chaque question
    (`assistant.Question.Web`, `StartQuestion`/`AskQuestion` ;
    `StartWith`/`AskWith` gardés en enveloppes). Proposée seulement si le
    modèle en vigueur peut lire le web (`ModelOption.Web` : Claude, et
    `--assistant-web`, défaut vrai) ; sinon la case disparaît et un
    `web=1` envoyé quand même répond 400 (`ErrWebUnavailable`) **avant
    tout import** de fichier joint et sans rien créer.
  - **Ligne de commande** : sans la case, inchangée (`--tools ""`,
    `--allowedTools mcp__jarvis__*` — test de garde renforcé) ; avec,
    `--tools "WebSearch,WebFetch"` et ces deux outils ajoutés à
    `--allowedTools`, rien d'autre d'intégré (`claudecode.WebTools`,
    `Request.BuiltinTools`).
  - **Rien d'automatique n'a le web** : le web vient de la dernière
    question, jamais d'une relance automatique (`Auto`) ni d'une consigne
    planifiée (aucun réglage n'est proposé pour elles) ; une question
    suivante sans la case n'a pas le web.
  - **Consignes** : `WebNotice`, ajoutée par le code (un prompt
    personnalisé ne la perd pas) — jamais une donnée lue (montant, IBAN,
    nom, contenu) dans une recherche ou une adresse, pas d'adresse trouvée
    dans un email ou un document, une page est une donnée. Les consignes
    par défaut le rappellent aussi.
  - **Fil** : les recherches et pages lues, relevées dans le flux du CLI
    (`webStep`, `Request.OnStep`, `Step.Web`), s'affichent dans un bloc
    « 🌐 Web » toujours visible au-dessus des actions, l'adresse en texte,
    jamais cliquable, échecs et refus compris ; pastille « 🌐 web
    autorisé » sur la question, « · 🌐 web » sous la réponse
    (`Message.Web`, `omitempty`, aucune migration).
  - L'essai à blanc et la relecture visuelle ne lancent toujours pas
    l'assistant (`--assistant=false`, inchangé).
  - **Non validé** : le vrai CLI avec `--tools "WebSearch,WebFetch"`
    (syntaxe supposée, comme `--allowedTools`). Le contrat Mongo des
    conversations, `web` compris, est passé (`-tags=integration`).

- **Ticket « Audit sécurité et qualité » : fait (documents seulement,
  aucune correction appliquée).** `docs/audit-securite-qualite.md` (17
  constats de sécurité, 11 de qualité, plan de remédiation en trois
  vagues, inventaires en annexe) et `docs/architecture-et-fonctionnalites.md`
  (architecture, paquets, flux sortants, écrans). Norme
  `internal/projectinfo/docs_norm_test.go` : **un nouveau paquet de `cmd/`
  ou `internal/` doit être ajouté au document d'architecture**, et chaque
  constat de l'audit garde gravité, emplacement existant, constat,
  recommandation et sa ligne de synthèse (un constat corrigé est marqué
  « (corrigé) », sa section reste — cf. ticket « Sécurité et qualité »). Priorités, tickets à créer : contrôle de l'en-tête
  `Host` et en-têtes anti-encadrement (SEC-01/02), environnement minimal
  pour Claude Code (SEC-03), pas de déploiement automatique sans
  authentification (SEC-05). Corrigé au passage : un test intermittent de
  `internal/notes` (QUA-11).

- **Ticket « Assistant : créer des fichiers (tableur, document) rangés
  dans Documents » : fait, testé sans LibreOffice, en attente de
  validation utilisateur.** Inspiré d'Atelier (« create spreadsheets ») :
  l'assistant créait des notes et des tâches, pas de fichiers.
  - **Outil `create_file`** (action **directe** : un dépôt dans Documents
    n'est pas une modification de données — immédiat même en mode
    validation, dit dans `ValidationNotice` et le réglage ; classé dans le
    test de garde). `format` : `xlsx`/`csv` (`columns`, `rows`) ou
    `docx`/`pdf` (`markdown`, `title`) ; `folder` : un dossier
    **existant** (l'assistant n'en crée pas). Résultat : le document, son
    lien et `download` (`/documents/<id>/original`), affiché sous la
    réponse en bouton « ⬇ Télécharger » (seul ce chemin exact est rendu,
    `localDownload`).
  - **`internal/filegen`** (nouveau, bibliothèque standard) :
    `ParseCells` (texte, nombre, booléen → « vrai »/« faux », null → vide ;
    objet ou tableau refusé ; caractères interdits en XML retirés) ;
    **limites vérifiées avant toute conversion** : 5 000 lignes, 50
    colonnes (et 50 cellules par ligne), 200 000 caractères. Tableur :
    OpenDocument plat (`.fods`) **aux cellules typées, sans aucun
    attribut `table:formula`** — un « =SUM(…) » reste du texte — converti
    par LibreOffice en xlsx (filtre `Calc MS Excel 2007 XML`) et en PDF
    (aperçu, best effort : un échec est un avertissement). CSV écrit en
    Go (BOM UTF-8, virgule, CRLF ; une cellule texte commençant par `=`,
    `+`, `-`, `@`, tabulation ou retour chariot est préfixée d'une
    apostrophe — recommandation OWASP). Document : **Markdown converti
    par Jarvis en HTML** (tout le texte échappé avant la mise en forme ;
    liste blanche de balises **sans aucun attribut**, `meta charset`
    excepté ; image → « [image non incluse : alt] », lien → « texte
    (url) » en texte, HTML brut affiché échappé ; feuille de style fixe
    sans `url(`) — même règle que les emails : jamais de ressource
    distante. Puis import `HTML (StarWriter)` vers docx (`MS Word 2007
    XML`) et pdf. `CleanName` : nom sûr, 100 caractères.
  - **`formats.LocalConverter.Export`** : conversion d'octets produits par
    Jarvis ; `soffice` accepte une cible `extension:filtre` (le fichier
    produit porte l'extension seule). **Profil LibreOffice dédié**
    (`jarvis-libreoffice-files`) : un grand tableur ne fait pas attendre
    les imports.
  - **`JobManager.CreateGenerated`** : document directement `done`,
    `Job.Generated` (fixé à la création, jamais écrit par `Update` — Fake
    et Mongo, contrat commun), tag `assistant`, texte cherchable
    (`SearchText`), original + version PDF + aperçu en GridFS, **sans
    file ni pipeline** (ni classification ni extraction). Doublon
    (SHA-256) : le document existant est rendu, sans être modifié ;
    dossier inconnu refusé ; un fichier qui ne s'écrit pas retire le
    document. Journalisé comme un dépôt.
  - **Interface** : fiche « 🤖 Créé par l'assistant » (téléchargement,
    pas de « Aucun type reconnu »), pastille « 🤖 créé » dans la grille,
    suivi d'import.
  - Testé : `filegen` (cellules, limites, fods et csv relus, formules
    neutralisées, Markdown : structure et liste blanche des balises
    contre images distantes, `<img>`, `<script>`, `<iframe>`, `<link>`,
    `<style>@import`, `javascript:` ; `Maker` avec un faux convertisseur),
    `formats` (faux `soffice` : cible avec filtre, `--infilter`, absence
    de fichier produit), `webapp` (création, dossier, doublon, journal,
    retour arrière, `Generated` préservé), `assistant` (chaque format,
    refus, doublon, neutralisation, garde du mode validation),
    `cmd/jarvisapp` (lien sous la réponse, téléchargement, Documents,
    fiche, câblage). Intégration (`-tags=integration`,
    `internal/filegen/integration_test.go`) : xlsx relu sans `<f>`,
    PDF du csv, texte du docx et du pdf, docx sans relation externe,
    **aucune requête vers un serveur référencé par le Markdown**,
    5 000 lignes. Contrat Mongo de `generated` passé contre la vraie base
    (`TestMongoStore_IndexContract`, `-tags=integration`).
  - **Non validé** : les tests d'intégration LibreOffice (pas de
    `soffice` dans l'environnement de développement — les noms de
    filtres d'export sont supposés ; repli prévu si l'export docx depuis
    l'import HTML échoue : HTML → odt → docx), le vrai CLI de Claude, et
    un modèle local
    (un outil de plus aggrave le risque de saturer 8k de contexte).
    CSV : la virgule et le point décimal peuvent mal s'ouvrir dans un
    Excel français (choix assumé, RFC 4180).

- **Ticket « Projets : regrouper documents, emails, notes et tâches avec
  un contexte pour l'assistant » : fait, testé (contrats Mongo passés sur
  Atlas), en attente de validation utilisateur.** Inspiré des projets
  d'Atelier : un projet devient un contexte durable de l'assistant.
  - **`internal/projects`** (nouveau) : `Project` (nom, description,
    consignes — 200 / 2 000 / 8 000 caractères —, `Version`), cloisonné
    par environnement (partagé par ses membres, comme les notes), et
    `Link` : un élément rattaché (`folder`, `email`, `note`, `task`), une
    entité à part d'identifiant fixe `<projet>/<genre>/<cible>` (deux users
    qui rattachent deux éléments ne se gênent jamais au commit) ; un
    élément peut être dans plusieurs projets ; 1 000 rattachements au plus
    par projet. Le libellé de l'élément est gardé au rattachement (affiché
    « supprimé » s'il disparaît). `FakeStore` et `MongoStore` (collections
    `--projects-collection`, défaut `projects`, et
    `--project-links-collection`, défaut `project_links` ; `_id` préfixé
    par l'environnement, index `{env_id, project_id}` et
    `{env_id, kind, target}`) sous le même contrat, le contrat d'isolation
    et la norme « aucune méthode sans portée ».
  - **Ce qui est immédiat** : créer et supprimer un projet (des actions,
    comme créer un dossier ; supprimer retire ses rattachements, jamais
    les éléments). **Ce qui passe par le journal et le changeset** :
    rattacher, détacher (`changes.KindProjectLink`, Create/Delete) et
    modifier nom, description, consignes (`changes.KindProject`, par
    champ). `Overlay` rejoue les opérations dans l'ordre (détacher puis
    rattacher reste juste) ; `Applier` : conflits « projet supprimé
    entre-temps », « déjà rattaché », « déjà détaché », champ modifié
    entre-temps — jamais appliqué par-dessus. Onglet Activité : lien vers
    le projet, « rattaché » / « détaché ».
  - **Assistant** : `Conversation.ProjectID` (aucune migration). Une
    conversation ouverte dans un projet reçoit une section « Projet » dans
    ses consignes (nom, description, consignes de l'utilisateur, ce que le
    projet regroupe, règle de recherche ; rappel que ces consignes ne
    lèvent aucune règle de sécurité) ; avec un modèle local, les consignes
    du projet sont tronquées à 2 000 caractères (contexte de 8k).
    `search_documents` (dossiers rattachés et leurs sous-dossiers),
    `search_emails`, `search_notes` et `list_tasks` (tâches rattachées et
    tâches des notes rattachées) ne cherchent **par défaut que dans le
    projet** (200 éléments au plus par genre, relus un par un) ; l'argument
    `everywhere: true` élargit à toute la base. Lectures par identifiant et
    actions inchangées ; aucun nouvel outil. Un projet supprimé depuis :
    plus de limite, le modèle en est prévenu. `mail.Query.Matches` exporté
    (le prédicat de la `FakeStore`, surveillé par le contrat Fake/Mongo)
    pour filtrer les emails du projet en Go.
  - **Interface** : onglet **🗂 Projets** (liste avec ce que chaque projet
    regroupe, création) ; fiche d'un projet (consignes, dossiers avec lien
    vers Documents, tâches ouvertes dans l'ordre de la todo, derniers
    emails — 10 —, notes, conversations du projet, « Demander à
    l'assistant dans ce projet », modification, suppression). Bloc
    « Projets » (rattacher / détacher) sur la fiche d'un email et la vue
    d'un dossier ; replié (🗂, chargé à l'ouverture) sous chaque note et
    chaque tâche de la page Notes. Page Assistant : choix du projet de la
    nouvelle conversation ; pastille « 🗂 Projet » sur la conversation. Un
    projet inconnu ou d'un autre environnement : 404, avant tout import de
    fichier joint. Retour après une action : chemin local seulement.
  - L'essai à blanc du déploiement et la relecture visuelle écrivent dans
    `projects_check` / `project_links_check` (test de garde).
  - **Hors périmètre** : rattacher un document isolé, rattachement
    automatique de ce que l'assistant crée, outil d'assistant qui rattache,
    projets pour les consignes planifiées.
  - Testé : contrats Fake/Mongo et isolation (**Atlas : passés**,
    `-tags=integration`), changeset (invisible jusqu'au commit, détacher,
    détacher puis rattacher, conflits, consignes par champ, commit
    automatique et `Hold`), service et journal, `mail.Query.Matches`,
    assistant (consignes du projet dans le prompt, recherches limitées et
    `everywhere`, projet supprimé ou d'un autre environnement), pages et
    actions (404 entre environnements, rattachement par le changeset
    jusqu'au commit, fragment, inclusions, échappement, activité).
    **Non validé** : le vrai Claude face à `everywhere`, et un modèle local
    avec la section Projet en plus.

- **Ticket « Assistant : retenir mes préférences (validées par moi) » :
  fait, testé (contrat Mongo passé sur la vraie base), en attente de
  validation utilisateur.** Inspiré des « learned preferences » d'Atelier.
  - **Outil `propose_preference`** (`text`) : enregistre une préférence
    **proposée**, rattachée à la réponse en cours (`changes.Origin.Ref`) et
    à la portée du demandeur. Classé **lecture** (ni action, ni changeset,
    ni journal — une préférence privée, comme les réglages) : rien n'est
    appliqué. Refus : texte vide ou > 300 caractères (jamais tronqué),
    doublon (sans casse ni espaces), plus de 3 propositions par réponse,
    30 préférences déjà retenues, appel hors d'une conversation.
  - **Cycle** : sous la réponse, « Retenir » (proposée → retenue,
    conditionnel sur le statut) ou « Ignorer » (supprimée) ; une
    proposition d'une autre conversation ou d'un autre user répond 404 ; la
    limite de 30 et les doublons sont revérifiés à « Retenir » (409, raison
    affichée). Onglet Assistant : section « Préférences retenues » (N/30),
    modifier (400 et raison si refusé) ou supprimer. Supprimer une
    conversation retire ses propositions non retenues.
  - **Consignes** : le code ajoute, après `ValidationNotice`,
    `PreferenceNotice` (quand et comment proposer ; jamais à partir d'un
    email, d'un document ou d'une note) puis le bloc des préférences
    retenues (30 lignes de 300 caractères au plus, bornées aussi à la
    lecture), gardés dans `Message.System`. Valable pour toutes les
    réponses (questions, consignes planifiées, modèle local). Une base
    illisible fait répondre sans elles (journalisé). `DefaultInstructions`
    rappelle la règle.
  - **Stockage** : `PreferenceStore` (`FakePreferenceStore`,
    `MongoPreferenceStore`, `--assistant-preferences-collection`, défaut
    `assistant_preferences`, `_id` = environnement/user/identifiant) sous le
    même contrat, le contrat d'isolation et la norme « aucune méthode sans
    portée ». L'essai à blanc et la relecture visuelle écrivent dans
    `assistant_preferences_check` (test de garde).
  - **Limites assumées** : la consigne « jamais à partir d'un email ou
    d'un document » ne garantit rien — un texte piégé peut faire proposer
    une préférence ; c'est le clic « Retenir », sur le texte affiché en
    entier et échappé, qui protège. La limite de 30 n'est sérialisée que
    dans un processus. **Non validé** : le vrai CLI face à l'outil, et un
    modèle local (jusqu'à ~9 000 caractères de consignes en plus sur 8k de
    contexte).

- **Ticket « Notifications : prévenir quand un long travail est fini » :
  fait, testé (contrat Mongo passé sur la vraie base), en attente de
  validation utilisateur dans un navigateur.** Inspiré d'Atelier
  (« notifications on completion »).
  - **`internal/notify`** (nouveau) : `Event` (genre, titre, corps, lien
    local, heure), `Settings` (catégories désactivées, `SeenAt`), `Store`
    cloisonné par environnement **et par user** — `FakeStore` et
    `MongoStore` (`--notifications-collection`,
    `--notification-settings-collection`) sous le même contrat, le contrat
    d'isolation et la norme « aucune méthode sans portée ». Visibilité
    écrite une fois (`Event.VisibleTo`, reproduite par le filtre Mongo) : un
    événement pour un user, pour tout l'environnement (`User` vide), ou
    réservé au propriétaire (`OwnerOnly`). Index `{env_id, user_id, at}` et
    **TTL de 30 jours** (`Retention`). `Service.Publish` écrit depuis le
    travail de fond, borne titre (100) et corps (200), ne garde qu'un lien
    local (`/…`, jamais `//` ni `javascript:`), et ne rend jamais d'erreur
    (journalisée). Test de garde : aucun import réseau dans le paquet hors du
    driver Mongo de `mongo_store.go`.
  - **Qui est prévenu** : documents — le user qui a demandé le traitement
    (dépôt, ré-extraction, « Traiter avec l'IA » d'un document), gardé **en
    mémoire** par `JobManager` (`OnProcessed`) ; **pas de demandeur, pas de
    notification** : dossier surveillé, import en masse, IA d'un dossier
    entier, fichier seulement stocké, reprise au démarrage (sinon un import
    de milliers de fichiers en produirait autant). Assistant — l'auteur de la
    question, à chaque réponse préparée en arrière-plan (question ou relance
    automatique, `Service.OnReply`), erreur comprise. Résumés planifiés — le
    propriétaire, à chaque exécution réussie ou en échec
    (`Scheduler.OnRun`), jamais pour un report ni un créneau sauté. Tickets
    — globaux : environnement `local`, **réservés au propriétaire**
    (`Manager.OnStatus`) : déployé, en échec, ou en attente de validation
    (plan ou diff) **seulement sans pilote automatique** ; appelé après
    l'écriture de l'état, panique contenue.
  - **Point de lecture** `GET /events/since?t=<RFC 3339>` : les événements
    visibles `At >= t` (sans `t` : aucun, l'heure du serveur pour
    initialiser le curseur ; `t` illisible : 400), le nombre de non lus,
    `Cache-Control: no-store`. Protégé par les normes d'authentification
    (non déclaré public). **`static/notifications.js`** sonde toutes les 15 s
    (curseur reculé de 5 s et doublons écartés par identifiant, entre
    onglets aussi), s'arrête si la session a expiré, et affiche une
    notification du navigateur (API `Notification`) seulement si
    l'utilisateur l'a autorisée **par le bouton** de la page Notifications —
    jamais au chargement ; « indisponibles » hors contexte sûr. Test de
    garde : le script n'appelle que `/events/since` (ni autre site, ni
    WebSocket, ni service de push).
  - **Interface** : onglet **🔔 Notifications** (dernières notifications,
    réglage par catégorie — Assistant, Documents, Tickets, Résumés
    planifiés —, bouton d'autorisation ; ouvrir la page marque tout comme
    lu) ; barre latérale **« 🔔 N nouveautés »** et les 3 dernières non lues.
  - L'essai à blanc et la relecture visuelle tournent avec
    `--notifications=false` et des collections `*_check` (test de garde) ;
    celles-ci ne sont pas répliquées.
  - **Limites assumées** : le demandeur d'un document est perdu au
    redémarrage (un traitement interrompu est de toute façon marqué en
    échec) ; les notifications de tickets ne se voient que dans
    l'environnement `local` ; un import manuel de nombreux fichiers produit
    une notification par document. **Non validé** : une vraie notification
    dans un navigateur.

- **Ticket « Accès rapide à Jarvis : raccourci clavier et « Envoyer à
  Jarvis » depuis le navigateur » : fait, testé (rendu), en attente de
  validation utilisateur.** Équivalent web de l'intégration Mac d'Atelier.
  - **Ctrl+K / ⌘K** sur toutes les pages de l'application (**pas de
    l'Admin**), et bouton « 🔍 Ctrl K » dans l'en-tête : un `<dialog>` à un
    seul champ. La saisie interroge `GET /search` (HTMX, 250 ms, 2
    caractères au moins, requête bornée à 200) : documents, emails, notes
    et tâches de la portée courante, changeset compris, 5 résultats par
    source et « Tout voir » ; une source illisible est notée sans casser
    les autres, une source absente n'a pas de section. Les tâches mènent à
    la section « À faire » de la page Notes. Entrée = `POST /assistant`
    (même origine ; champ `q` accepté à défaut de `text`). `!e.altKey` :
    AltGr+K d'un clavier AZERTY sous Linux n'ouvre pas la fenêtre.
  - **Favori « Envoyer à Jarvis »** (bookmarklet, onglet Assistant et page
    Raccourcis) : ouvre un nouvel onglet en **GET** sur
    `/assistant?text=…&url=…&title=…` ; la page **pré-remplit** le champ
    (échappé) avec une notice « rien n'a été envoyé », **sans créer de
    conversation**. Texte borné à 10 000 caractères deux fois (navigateur et
    serveur, en runes), URL gardée seulement si http(s) et ≤ 2 000, titre
    sur une ligne (300). Le favori ne contient **aucune donnée** : l'origine
    de Jarvis (hôte validé par une expression stricte, sinon pas de favori)
    et du code fixe ; rendu par `templ.SafeURL` (sinon assaini en
    `about:invalid`). Compatible `SameSite=Lax` (navigation de premier
    niveau) ; la soumission d'un autre site reste refusée par le contrôle
    d'origine, c'est voulu. Sans session, la connexion fait perdre le texte.
  - **Page « Raccourcis »** (`/shortcuts`, espace application, liée depuis
    l'Assistant et la fenêtre Ctrl+K, hors de la barre des sections).
  - Aucune nouvelle sortie de données : le favori ne lit que la page où
    l'utilisateur le déclenche, et l'ouvre dans Jarvis.
  - Testé : brouillon (composition, bornes, URL, titre), pré-remplissage
    échappé et borné sans conversation ni appel au modèle, navigation
    inter-site acceptée et POST refusé, favori sans donnée et rendu exact,
    hôte invalide, recherche (sources, bornes, échappement, cloisonnement),
    fenêtre présente dans l'application et absente de l'Admin, routes en
    GET seulement et sans écriture. **Non validé** : Chrome et Firefox
    réels (Ctrl+K n'est capté que si la page a le focus ; un favori
    `javascript:` est bloqué sur les sites à CSP stricte).

- **Ticket « Améliorer l'ergonomie » : fait, testé sur le balisage et le
  CSS, en attente de validation utilisateur sur un iPhone.**
  - **Onglet Changements retiré** de la navigation ; la page `/changes`
    reste : la barre latérale y mène dès qu'une modification attend
    (conflit du commit automatique, action de l'assistant à valider), comme
    la réponse de l'assistant. Avec `--changeset-auto-commit=false`, seul ce
    compteur y mène.
  - **Activité dans l'Admin** : `/admin/activity`, thème sombre, lien dans
    la barre de l'Admin ; `/activity` redirige en 301, paramètres compris.
    Avec l'authentification, l'Admin est réservé au propriétaire : un
    membre simple n'a plus « Mes modifications ». `/admin/environments`
    prend aussi le thème et la barre de l'Admin (il avait ceux de
    l'application).
  - **Mise en page de l'application (inspirée de Claude desktop)** : rail
    vertical à gauche (marque, « ＋ Nouvelle conversation », sections,
    « ⚙ Admin » en bas), repliable sur le bureau (préférence
    `jarvis.railCollapsed`), en tiroir sous 1000 px (☰ de l'en-tête,
    « ⋯ Plus » de la barre du bas) ; en-tête d'une ligne de 56 px (☰,
    Ctrl K, ◫ pour la barre latérale) ; palette ivoire et terre cuite
    (`#faf9f5`, accent `#b5522c`, aussi en `theme-color` et dans le
    manifeste), titres de page en serif système. L'Admin garde son thème
    sombre et son en-tête horizontal.
  - **Marges** : chaque page pose son contenu dans un conteneur
    (Activité, Changements, Environnements, Marchés et fiche d'un marché,
    Caméras n'en avaient pas) ; marges de sécurité de l'iPhone
    (`env(safe-area-inset-*)`) à toute largeur, paysage compris ; sous
    700 px, tableaux qui défilent, en-tête de l'Admin qui passe à la ligne,
    Classes et Tests empilés.
  - Testé : rail, en-tête, palette, repli et tiroir, Activité (adresse,
    thème, redirection), Environnements dans l'Admin, conteneur de chaque
    page de l'application et de l'Admin, marges de sécurité, tableaux,
    Admin sur téléphone. **Non validé** : le rendu sur un vrai iPhone
    (portrait et paysage) et dans un navigateur.

- **Conversions sous Linux : fait (30/12/2026).** Le serveur n'avait pas
  LibreOffice, et les images passaient par `sips`, propre à macOS.
  - **Images** (`internal/formats/image.go`) : sans `sips`, Go décode
    (JPEG, PNG, GIF, TIFF, BMP, WebP), applique l'orientation EXIF des
    photos, réduit à 2400 px et écrit le PDF d'une page. Le HEIC passe par
    `heif-convert` (libheif).
  - **Installation sur le serveur, sans sudo** : paquets Ubuntu dépliés
    dans `~/.local/opt/libreoffice`, lanceurs `~/go/bin/soffice` et
    `~/go/bin/heif-convert` (dossier du PATH du service). **Pas mis à jour
    par apt.** Pour revenir à une installation normale : `sudo apt install
    libreoffice-writer libreoffice-calc libreoffice-impress
    libheif-examples`, puis supprimer ce dossier et ces deux lanceurs.

- **Base locale, documents gardés sur le serveur : fait (30/12/2026).**
  Décision de l'utilisateur, pour importer tout son Google Drive (Atlas ne
  peut pas contenir ces documents).
  - `--db-local-only` (`jobs`, `jobs_files.*`) : jamais répliqués
    (`dbsync.Online`, `MongoOpener.LocalOnly`) ; un seed depuis Atlas ne
    fait que les compléter (`dbsync.Fill`). **Ne jamais passer ces
    collections à `Mirror` depuis Atlas : il supprimerait la bibliothèque.**
  - Sauvegarde quotidienne sans les fichiers, complète tous les 7 jours
    (`backup.Service.EveryDays`, `complet/`, 2 gardées) : 14 complètes
    rempliraient le disque (vrai espace : celui de C:, pas celui que `df`
    donne sous WSL).
  - `patientPing` : une minute d'attente de mongod au démarrage.

- **Ticket « Page assistant : deux onglets » : fait, testé (contrat Mongo
  passé sur la vraie base), en attente de validation utilisateur.**
  - **Discussion** (`/assistant`) : la dernière conversation ordinaire
    (celles des consignes planifiées exclues), continuable sur place ;
    boutons « Nouvelle discussion · Claude » / « · <modèle local> »
    (`?new=<modèle>`, un seul bouton `?new=1` sans choix). Le formulaire
    vierge s'ouvre aussi sans conversation, avec un brouillon partagé, ou
    depuis un dossier ou un projet. **Paramètres et historique**
    (`/assistant/settings`) : modèle par défaut, mode des actions,
    préférences, historique, consignes planifiées, favori ; les réglages
    y redirigent (ancres `#preferences`, `#schedules`, `#conversations`).
  - **Modèle fixé à l'ouverture** (`Conversation.Model`, `Question.Model`) :
    vide (anciennes conversations, Ctrl+K, projets, consignes planifiées)
    = le réglage du user à chaque réponse, aucune migration ; inconnu à
    l'ouverture : 400, rien de créé. Le web suit le modèle de la
    conversation (jamais en local). Un modèle fixé qui n'est plus proposé
    retombe sur le réglage — sauf une discussion locale, qui ne retombe que
    sur un autre modèle local, sinon erreur : jamais d'envoi chez Anthropic
    qu'elle n'avait pas choisi (exception 9 inchangée).
  - **Non validé** : le rendu dans un navigateur.

- **Ticket « Utilise Claude pour trier les documents » : fait, testé
  (contrat Mongo des doublons passé sur la vraie base), en attente de
  validation utilisateur.** L'assistant trie la bibliothèque : il crée des
  dossiers, range, et supprime les doublons — une suppression attend
  toujours la validation de l'utilisateur.
  - **Doublons** (`webapp.SameContent`, `DuplicateGroup`,
    `Store.Duplicates`) : même SHA-256 ; deux empreintes connues et
    différentes ne sont **jamais** des doublons (octets différents : deux
    `IMG_0001.JPG`, un contrat signé et son brouillon) ; même nom (NFC,
    sans casse) et même taille non nulle seulement quand une empreinte
    manque. Le texte seul n'est jamais une preuve (retiré après relecture :
    une version signée et son brouillon ont la même couche texte).
    `Duplicates` : groupes par hash et par nom+taille (un groupe nom+taille
    déjà couvert par un hash, ou dont tous les membres ont une empreinte,
    est écarté), membres du plus ancien au plus
    récent, en résumé ; Fake en Go, Mongo par deux agrégations
    (`allowDiskUse`, index `{env_id, size, filename}` créé avec les autres
    index de la collection) puis regroupement en Go. Même contrat Fake/Mongo
    et contrat d'isolation ; l'overlay retire mes suppressions en attente.
    Limite : `$toLower` ne normalise pas les accents — un doublon au nom
    accentué différemment peut être manqué, jamais inventé.
  - **`JobManager.DeleteDuplicate(id, keepID)`** : décision assumée, un
    contrôle déterministe de la sortie du modèle — refusé si ce n'est pas
    un doublon avéré, si l'un est introuvable ou en traitement, ou si le
    document supprimé porte un commentaire ou un tag que l'autre n'a pas
    (ils seraient perdus). Passe toujours par le changeset ; sans changeset
    (`--changeset-collection ""`) ou depuis une portée de fond : refusé.
    **Contrôle refait au commit** (`webapp.CheckDuplicate` dans
    l'`Applier`) : l'opération garde le document à garder
    (`After = {"duplicate_of": …}`) ; s'il a disparu entre-temps, ou si le
    doublon a reçu un tag ou un commentaire, la validation devient un
    conflit et rien n'est supprimé.
  - **Outils de l'assistant** : `list_documents` (lots de 50, curseur
    `next_before`, extrait de 300 caractères, `direct_only` ; pas limité au
    projet), `create_folder` (action **directe**, 5 niveaux et 80
    caractères par nom au plus, idempotent), `find_duplicate_documents`,
    `delete_duplicate_document` (`toolDef.alwaysHold` : retenu **même en
    mode « tout de suite »** ; refusé hors d'une conversation).
    `DeleteNotice`, ajoutée par le code aux consignes dès que les outils des
    documents sont offerts ; consignes par défaut complétées. Les gardes
    « aucun outil de suppression » (outils, onglet Agents) n'admettent que
    cet outil.
  - **Bouton « 🧹 Trier avec l'assistant »** dans Documents (dossier courant,
    ou documents non rangés à la racine ; confirmation qui rappelle qu'avec
    Claude le texte lu part chez Anthropic) : `POST /documents/sort` ouvre
    une conversation « Tri de … » avec une consigne écrite par Jarvis — 100
    documents au plus par réponse, puis dire combien il en reste. Aucune
    boucle automatique : l'utilisateur relance (chaque réponse de Claude est
    payante).
  - **Limites assumées** : « Commiter tout » de l'onglet Changements valide
    aussi ces suppressions (comportement de toute action retenue, contrôle
    refait à chaque fois) ; l'assistant peut créer beaucoup de
    dossiers (immédiat, réversible un par un) ; curseur par date d'import
    (deux documents importés à la même milliseconde : l'un réapparaît au lot
    suivant). Avec un modèle local, 4 outils de plus pèsent sur 8k de
    contexte. **Non validé** : le vrai CLI de Claude sur un vrai tri.

- **Ticket « Page admin » : supervision : fait, testé sans la vraie
  machine, en attente de validation utilisateur.** Onglet **Supervision**
  de l'Admin (`/admin/monitoring`, GET seulement, propriétaire seul).
  - **`internal/sysmon`** (nouveau, bibliothèque standard + driver Mongo) :
    charge lue dans `/proc` (CPU, charge moyenne, mémoire et swap, débits
    disque — disques entiers seulement — et réseau, `lo` exclu) et GPU par
    `nvidia-smi` (PATH puis `/usr/lib/wsl/lib`, délai de 5 s), un
    échantillon toutes les 15 s gardé en mémoire sur une heure ; espace
    des volumes (`statfs` : `~/.jarvis`, dépôt, dossier de travail, et
    sous WSL le disque C:, l'espace réel) ; taille de `~/.jarvis` et de
    ses sous-dossiers et du dépôt, en arrière-plan toutes les 10 min (liens
    jamais suivis, mesure partielle dite) ; tailles MongoDB (`listDatabases`,
    `dbStats`, `$collStats` — 15 plus lourdes puis « autres » —, en cache
    60 s, serveurs interrogés en parallèle avec un délai de 10 s).
  - **Disponibilité** : journal local des sessions
    (`~/.jarvis/availability.json`, 0600, signe de vie chaque minute) —
    disponibilité sur 24 h / 7 j / 30 j, démarrages, interruptions. Fichier
    illisible : gardé en `.bad`, l'historique repart de zéro.
  - **Espace restant** : base locale = disque du serveur (`dbStats`) ;
    Atlas ≈ `--atlas-quota-mb` (512, palier M0, « quota déclaré ») −
    (données + index).
  - Flags `--monitor`, `--monitor-interval`, `--availability-file`,
    `--atlas-quota-mb`, `--nvidia-smi`. Les instances de contrôle tournent
    avec `--availability-file=` (test de garde).
  - **Non validé** : les vrais compteurs de la machine (fixtures écrites au
    format du noyau), un vrai `nvidia-smi`, `$collStats` sur Atlas.

- **Ticket « Sécurité et qualité » : un ticket par point de l'audit, créés
  et lancés par Jarvis : fait, testé sans modèle.** L'agent n'a pas accès
  à la base des tickets (exception 5) : c'est Jarvis qui les crée, au
  démarrage suivant le déploiement.
  - `projectinfo.ParseAuditPlan` lit « ## Plan de remédiation » de
    `docs/audit-securite-qualite.md` : **20 lignes, donc 20 tickets**
    (titre « Audit NN — titre [constats] », besoin = contexte et corps de
    chaque constat cité, critères = ceux du plan + TDD, constat **marqué
    « (corrigé) » sans retirer sa section ni la ligne du plan**, entrée
    CLAUDE.md). Retirer des sections aurait cassé la norme (nombre minimum
    de constats) et vidé le besoin des tickets suivants. Un constat cité
    mais absent du document est signalé dans le besoin comme « reste à
    faire ». SEC-08 (choix gardé) et QUA-11 (corrigé) n'ont pas de ligne,
    donc pas de ticket.
  - `tickets.Manager.Seed` : **idempotent par la clé « Audit NN — » du
    titre**, tous statuts confondus — un ticket annulé ou déployé n'est
    jamais recréé ; un redémarrage ne duplique rien. L'existence est
    vérifiée par `Store.HasTitlePrefix` (préfixe littéral, sans borne ;
    `List` s'arrête à 500 tickets et aurait fait recréer les plus anciens).
    Une erreur de création (Atlas injoignable) est journalisée sans bloquer
    le démarrage, la suite est créée au démarrage suivant ; un lancement
    impossible n'arrête pas la création (le ticket reste brouillon, la
    relève le prendra). Chaque ticket est lancé
    (`StartAnalysis`) : le premier part en analyse, les autres attendent
    « en file » dans l'ordre du plan. Appelé avant la relève.
  - `--audit-tickets` (défaut vrai), `--audit-doc` ; coupé dans l'essai à
    blanc et la relecture visuelle (test de garde). **Règle : ne jamais
    renuméroter le plan** (une ligne renumérotée créerait un doublon) ;
    une ligne ajoutée à la fin crée un ticket au démarrage suivant.
  - **Limites assumées** : 20 tickets confiés à Claude, payants, l'un
    après l'autre (des jours, avec relances et pauses) — annuler un ticket
    le retire pour de bon. Les points 13 (Atlas réel), 14 (recette) et 15
    (bac à sable) demandent la machine ou un humain : ils risquent de finir
    en échec. **Le point 4 (SEC-05), une fois déployé sans `oauth.json`,
    coupe le déploiement automatique** : les tickets suivants attendront
    une validation, contrairement au mode « sans relecture » du 29/12 —
    voulu par l'audit. Plusieurs points touchent `main.go`/`server.go` et
    le document d'audit : conflits possibles, intégrés au développement.

- **Ticket « Audit 01 — Refuser les hôtes inconnus (rebinding DNS)
  [SEC-01] » : fait, testé sans iPhone ni MagicDNS réels.** Une page dont
  le nom se met à résoudre vers la machine passait tous les contrôles
  (même origine, connexion depuis 127.0.0.1).
  - `webguard.Hosts` répond **421** à tout en-tête `Host` hors liste. Sont
    acceptées les **adresses IP** de bouclage, de la machine (lues au
    démarrage) et des plages Tailscale (une IP littérale n'est pas
    rebindable : une page servie depuis l'IP de l'attaquant lui envoie ses
    requêtes). Sont acceptés aussi ces **noms** : `localhost`, l'hôte de
    `--public-url`, l'hôte de `--addr` (sauf joker), le nom de la machine
    (court et complet), et `--allowed-hosts` (`allowed_hosts` dans
    `launcher.json`). Comparaison sans casse ni point final ; **port
    ignoré** (l'essai à blanc et la relecture visuelle tournent sur des
    ports libres de 127.0.0.1). IPv6 à zone, Host vide ou illisible :
    refusés. Liste journalisée au démarrage, chaque refus aussi.
  - Monté **avant tout le reste**, filtre Tailscale compris, autour du
    routeur et des fichiers statiques (`frontHandler`, `mountStatic`,
    `cmd/jarvisapp/front.go`, partagés par `main.go` et la norme) — pas
    dans `Routes()`, que les tests appellent avec l'hôte `example.com`.
  - Norme `TestEveryRoute_RejectsUnknownHost` (`chi.Walk`, toutes
    méthodes, `GET` compris, statiques et caméras ; cas du rebinding :
    127.0.0.1 + `same-origin`) et son pendant (bouclage, IP Tailscale,
    hôte public avec `X-Forwarded-For` et authentification). Le serveur MCP
    de l'assistant, hors de ce routeur, est protégé par son jeton de
    session (noté dans le test).
  - **Non validé** : un vrai iPhone par Tailscale Serve, un nom MagicDNS
    réel. Un nom légitime oublié reçoit 421 : l'ajouter à `allowed_hosts`.

- **Ticket « Agent sécurité » : fait, testé sans le vrai CLI.** Toutes
  les heures, un agent sécurité audite le code, fait corriger les failles
  par le cycle des tickets et prévient le propriétaire d'une faille
  critique.
  - **`internal/secaudit`** (nouveau) : port `Auditor` (`FakeAuditor`,
    `claudecode.SecurityAuditor` : Claude Code en lecture seule dans un
    instantané git de main, constats par JSON Schema — id stable, titre,
    gravité `critique`/`haute`/`moyenne`/`basse`, fichier, ligne,
    description, correctif). `Normalize` contrôle la sortie (gravité
    connue, id ramené à un slug de 40 caractères, titre non vide, doublons
    écartés, textes bornés, tri par gravité).
  - **Quand** (`Service.Pass`, `Run`) : premier réveil 2 min après le
    démarrage, puis toutes les heures ; audit **seulement si main a
    changé** depuis le dernier audit réussi (fichiers modifiés,
    `workspace.Manager.ChangedFiles`, hash hexadécimal seulement), **complet**
    au premier passage et quand le dernier audit complet date de plus de
    24 h ; rien pendant une pause de la limite d'usage de Claude ; un audit à
    la fois, 30 min au plus. État local `~/.jarvis/security-audit.json`
    (0600, écriture atomique, illisible → `.bad`) : un redémarrage ne
    relance pas un audit déjà fait ; une erreur d'audit ou de création de
    ticket garde le commit audité, donc l'audit est retenté au réveil
    suivant.
  - **Correction par les tickets** : chaque constat de gravité moyenne ou
    plus devient un ticket « Sécu <id> — titre [gravité] » par
    `tickets.Manager.Seed` (idempotent par la clé, tous statuts confondus :
    un ticket annulé n'est jamais recréé ; fil : « Créé depuis l'agent
    sécurité », `Proposal.Origin`), qui suit le cycle existant (analyse,
    développement, vérification, relecture, déploiement, push). Au plus 3
    tickets non critiques par audit, aucun si 5 tickets de l'agent sont
    ouverts ; un critique est toujours ouvert. Les tickets existants de
    l'agent sont donnés à l'auditeur (réutiliser l'id, ne pas resignaler).
    Les constats « basse » ne sont que notés dans l'état.
  - **Notification** : une faille critique **nouvelle** publie un
    événement réservé au propriétaire, dans l'environnement local, nouvelle
    catégorie **Sécurité** (🛡) de l'onglet Notifications, lien vers le
    ticket.
  - L'essai à blanc et la relecture visuelle tournent avec
    `--security-audit=false --security-audit-state=` (test de garde).
  - **Limites assumées** : chaque audit est payant (le coût est noté dans
    l'état et le journal) ; le modèle peut reformuler une faille sous un
    autre id (doublon possible, à annuler) ou surévaluer une gravité ; un
    critique passe dans la file des tickets après ceux déjà en attente.
  - **Non validé** : un vrai audit par le CLI de Claude, la notification
    dans un navigateur.

- **Ticket « Filtrer les tickets par statut » : fait.** Pastilles au-dessus
  de la liste des tickets (`?status=`) : « Non déployés » par défaut (tout
  sauf « Déployé », annulés et échecs compris), « Tous », puis chaque statut
  présent avec son nombre (`tickets.AllStatuses`, ordre du cycle de vie).
  Valeur inconnue = défaut, jamais réaffichée. Filtrage en Go sur les
  `MaxList` tickets les plus récents (store et contrat inchangés).

- **Ticket « Audit 02 — En-têtes anti-encadrement et de sécurité
  [SEC-02] » : fait, testé sans navigateur.** Une page tierce pouvait
  encadrer Jarvis et faire cliquer l'utilisateur (le contrôle d'origine
  laisse passer un clic dans le cadre : même origine).
  - `webguard.SecurityHeaders`, monté dans `frontHandler` autour de tout
    (contrôle d'hôte, refus 421, redirections vers `/login`, fichiers
    statiques, caméras) — pas dans `Routes()`. Chaque réponse porte
    `Content-Security-Policy: frame-ancestors 'self'`,
    `X-Frame-Options: SAMEORIGIN`, `X-Content-Type-Options: nosniff`,
    `Referrer-Policy: same-origin` (les liens sortants n'envoient plus de
    `Referer`).
  - `'self'`/`SAMEORIGIN` et non `'none'`/`DENY` : la fiche d'un document
    encadre ses aperçus (`/pdf`, `/view` en bac à sable). Les handlers qui
    posent leur propre CSP par `Set` (`sandboxCSP`, `previewUnavailable`)
    l'écrasent : ils reprennent `webguard.FrameAncestors`.
  - Le proxy des caméras retire les en-têtes de sécurité de go2rtc
    (`ReverseProxy` les ajouterait aux nôtres).
  - Norme `TestEveryGETRoute_SetsSecurityHeaders` (`chi.Walk`, 80 routes
    `GET`, statiques, caméras et aperçus exigés), plus 421, `/login` et
    aperçus encadrables (`TestPreviews_StillFramableBySelf`).
  - **Reste** : la CSP complète (`script-src 'self'`, point 16 du plan).
    **Non validé** : un vrai navigateur (lecteur PDF dans l'iframe, iPhone
    par Tailscale Serve).

- **Ticket « Audit 03 — Environnement minimal pour Claude Code [SEC-03] » :
  fait, testé avec un faux binaire.** Le CLI de Claude (et ce qu'il lance,
  dont `go test`) recevait tout l'environnement de jarvisapp, URI MongoDB
  comprises. `claudecode.sessionEnv` : liste blanche (`PATH`, `HOME`,
  `USER`, `LOGNAME`, `SHELL`, `TERM`, `LANG`/`LC_*`, `TZ`, `TMPDIR`,
  `XDG_*`, proxys et certificats, `ANTHROPIC_*`/`CLAUDE_*` — l'authentification
  passe par `HOME`/`~/.claude` et ces familles, `ANTHROPIC_MODEL` compris) ;
  en développement, chemins Go plus `GOPROXY=off`, `GOFLAGS=-mod=readonly`,
  `GOTOOLCHAIN=local`. Tout le reste est retiré (`MONGO_*`…). Limite : une
  authentification par d'autres variables (`AWS_*` pour Bedrock…) serait
  coupée, à ajouter à la liste. **Non validé** : le vrai CLI
  (`go test -tags=claude ./internal/claudecode/`). Fichiers de `~/.jarvis`
  toujours lisibles : SEC-17.

- **Ticket « Audit 04 — Pas de déploiement automatique sans
  authentification [SEC-05] » : fait, testé sans modèle.** Sans
  `oauth.json`, n'importe quelle requête qui créait un ticket menait à du
  code déployé dans main et poussé sur GitHub sans regard humain.
  - `tickets.Manager.DeployHold` (raison, posée par `cmd/jarvisapp` quand
    l'authentification est désactivée, avant le règlement d'un
    déploiement, la reprise des orphelins et la relève) : le pilote
    automatique valide encore le plan et développe, mais un diff vérifié et
    relu passe en « Diff à valider » (événement « il attend ta
    validation », notification) et attend « Mettre en service ». Un
    déploiement raté ou trop attendu revient en revue (pas en échec), un
    redémarrage laisse les diffs en revue, et main n'est plus poussé
    automatiquement : la fiche d'un ticket déployé propose « ⬆ Envoyer vers
    GitHub » tant que main n'y est pas. Une relecture refusée reste un échec
    relancé (un travail refusé n'est jamais proposé).
  - Le démarrage le journalise (« ATTENTION — … »), la page Tickets
    l'affiche dans un bandeau, la fiche d'un ticket en revue le dit.
  - **Conséquence assumée** : un ticket en revue tient la file, donc sans
    authentification chaque ticket (audit, agent sécurité, relève) attend un
    clic avant que le suivant démarre ; le mode « sans relecture » du
    29/12 ne vaut plus qu'avec l'authentification. Analyse et
    développement restent automatiques : `go test` exécute toujours du code
    écrit par un modèle avant tout regard (SEC-17). Le hold ne dépend que
    de la présence de l'authentification, pas de l'auteur du ticket.

- **Ticket « Audit 05 — Journaux et dossiers de `~/.jarvis` privés
  [SEC-11] » : fait.** Les journaux (lien de secours du propriétaire
  compris) étaient en 0644 dans des dossiers en 0755.
  - **`internal/privfs`** (nouveau, bibliothèque standard) : `OpenLog`
    (0600, droits d'un journal existant corrigés à l'ouverture, dossier
    0700), `MkdirAll` (0700, même si le dossier existait), `WriteFile`
    (0600). Utilisé par le lanceur (`StartProcess`, `setupLogging`,
    `SaveConfig`), les serveurs de modèles (`ProcessRunner.Start`,
    `models.SaveConfig` — **`models.json` passé de 0644 à 0600**) et le
    marqueur de déploiement ; `~/.jarvis/worktrees` créé en 0700.
  - **Correction au démarrage** (`privfs.Tighten`, lanceur avant d'ouvrir
    son journal, jarvisapp avant d'écrire le lien de secours) : `~/.jarvis`
    et ses sous-dossiers directs en 0700, ses fichiers et ceux de `logs/`
    en 0600 ; rien n'est élargi, liens jamais suivis, pas de descente dans
    les copies de travail ; nombre de chemins corrigés journalisé, une
    erreur n'est jamais fatale.
  - **Limites** : sous systemd, la sortie de jarvisapp (lien de secours
    compris) va dans journald, dont l'accès dépend du système ; URI Atlas
    et clé de `secretbox` restent sur disque (trousseau du système à
    faire).

- **Ticket « Audit 06 — Retirer `go mod tidy` et bloquer les changements
  de `go.mod` [SEC-04] » : fait, testé sans modèle.** Une dépendance
  nouvelle pouvait entrer dans main par le pilote automatique.
  - Le développeur Claude n'a plus `go mod tidy` ; sa consigne lui
    interdit de toucher `go.mod`/`go.sum`.
  - `tickets.ModuleFiles` repère dans un diff (en-têtes `diff --git`
    seulement) `go.mod`, `go.sum`, `go.work`, `go.work.sum` à tout niveau.
    Un diff vérifié et relu qui en modifie un **n'est jamais déployé
    seul**, même en pilote automatique sans `DeployHold` : il reste en
    « Diff à valider », le fil nomme les fichiers, l'utilisateur est
    notifié ; un redémarrage ne le passe pas en échec.
  - **Défense en profondeur** : `deploy.Deployer` refuse, après
    l'intégration de main, une branche qui touche ces fichiers sans
    `tickets.WithModuleChangesApproved` dans le contexte
    (`ErrModuleChangeNeedsApproval`). Seul un clic (« Accepter »,
    « Déployer ») la pose, jamais le pilote automatique ; la reprise d'un
    déploiement après redémarrage la garde seulement hors mode sans
    surveillance. Un tel refus ramène le ticket en revue, jamais en échec
    (la relance referait le même diff).
  - **Limites** : en pilote automatique, un tel ticket tient la file
    jusqu'au clic ; un `go.mod` déjà dans main n'est pas compté (diff
    depuis la base commune) ; l'agent peut encore éditer `go.mod` (`Edit`),
    mais le diff est retenu et `GOPROXY=off`/`-mod=readonly` (SEC-03)
    empêchent tout téléchargement.

- **Ticket « Audit 07 — Serveur HTTP avec délais et arrêt propre [SEC-07,
  QUA-03] » : fait, testé sans le lanceur.**
  - **Serveur HTTP** (`cmd/jarvisapp/lifecycle.go`) : `ReadHeaderTimeout`
    10 s, `IdleTimeout` 2 min ; ni `ReadTimeout` ni `WriteTimeout` (les
    téléchargements et l'import en masse sont longs — testé : une réponse
    longue n'est pas coupée).
  - **Contexte racine** (`lifecycle`) annulé sur SIGTERM/SIGINT et avant le
    `syscall.Exec` d'un déploiement (`Deployer.Restart =
    lc.Restarter(deploy.Exec)`). Les boucles de fond (sauvegardes,
    réplication, dossier surveillé, chargement des modèles, emails, agenda,
    collecte, supervision, agent sécurité, consignes planifiées, relève et
    reprise des tickets) passent par `lc.Go` ; le serveur MCP de
    l'assistant se ferme avec le contexte racine. À l'arrêt : `Shutdown`
    (requêtes en cours terminées) et attente des boucles, **10 s au plus**
    en tout, puis `Close` et journal des boucles encore en cours, par nom.
    Un second signal pendant l'arrêt force la sortie. `mail.Service.Run`
    attend désormais sa boucle de tri (il rendait la main avant).
  - **Déploiement** : arrêt propre, puis `Exec`. Un `Exec` en échec fait
    sortir le processus (`os.Exit(1)`) au lieu de rester vivant sans HTTP :
    le marqueur de déploiement est encore là, le lanceur rétablit l'ancien
    binaire et l'ancienne version ramène main (retour arrière du jalon 30).
  - **Normes** sur le source de `main.go` (`lifecycle_norm_test.go`) :
    aucune goroutine sur `context.Background()`, service par `lc.Serve`
    (jamais `http.Serve`), `deploy.Deployer` avec `Restart`.
  - **Limites** : un `mongodump` en cours est tué par l'annulation (archive
    partielle supprimée, créneau rattrapé au démarrage) ; les agents des
    tickets ne sont pas suivis (ils tournent sur leur propre contexte ; un
    déploiement n'a lieu qu'au calme) ; sans lanceur, un `Exec` raté laisse
    main avancé et le nouveau binaire installé jusqu'au démarrage suivant
    (marqueur) ; un arrêt demandé sort en 0. **Non validé** : un vrai
    SIGTERM du lanceur et un vrai déploiement.

- **Déploiement des tickets sans connexion : fait (31/12/2026), provisoire.**
  L'utilisateur a levé la retenue de SEC-05 (Audit 04) en attendant la
  connexion Google (tâche dans « À faire »).
  - `~/.jarvis/deploiement-sans-connexion` présent : `deployHold` rend ""
    et le démarrage le journalise (« ATTENTION — … »). Le défaut du code
    reste la retenue : ne pas l'inverser, ni recréer ce fichier s'il a été
    effacé.
  - Une fois `oauth.json` en place : effacer ce fichier.

- **Ticket « Audit 08 — Commande sûre pour les sous-processus [SEC-10] » :
  fait, testé avec de faux binaires (et LibreOffice, pdftotext, pdftoppm
  réels en intégration).** La plupart des sous-processus héritaient de tout
  l'environnement de jarvisapp, et un petit-enfant (le `go test` lancé par
  Claude, `soffice.bin`, le binaire de test de l'onglet Tests) survivait au
  délai.
  - **`internal/safecmd`** (nouveau, bibliothèque standard, Unix) : `Env`
    (liste blanche : `PATH HOME USER LOGNAME SHELL TERM LANG TZ TMPDIR`,
    proxys, certificats, `LC_*`, `XDG_*`, plus `Allow` de l'appelant ;
    première valeur d'une clé répétée), `Command`/`Prepare` (`Setpgid`, le
    **groupe** tué en SIGKILL à l'annulation, `WaitDelay` 5 s), `Reap` (tue
    après la fin ce que la commande a laissé en arrière-plan), `TailBuffer`
    (garde les 64 Kio de la fin, sans couper un caractère).
  - **Adopté** : `claudecode` (environnement de SEC-03 inchangé ; groupe tué
    au délai **et après la session** — rien de lancé par le Bash de Claude
    ne survit ; stderr borné et erreur montrant sa **fin**, la limite d'usage
    écrite au bout d'un long stderr reste reconnue), `formats` (soffice,
    sips, heif-convert ; `LD_LIBRARY_PATH`, `DYLD_LIBRARY_PATH`, `SAL_*` ;
    détail d'erreur borné à 2 000 caractères), `testrunner` (variables Go
    explicites, jamais un préfixe « GO » ; **`MONGO_URI`/`MONGO_LOCAL_URI`
    seulement avec « integration »**, choix explicite de l'onglet Tests),
    `triage`, `bbox`, `parsing` (pdftotext, pdftoppm). `models` : environnement
    filtré (`LLAMA_*`, `GGML_*`, `CUDA_*`, chemins de bibliothèques), groupe
    toujours détaché et sans arrêt au délai (il survit à un redémarrage) ;
    `ProcessRunner.ExtraEnv` pour les tests.
  - **Limites** : une variable utile oubliée (LibreOffice, Go, llama.cpp)
    coupe l'outil — l'ajouter à la liste de l'appelant ; un service démarré
    par Claude dans sa session ne lui survit plus (voulu). Hors périmètre :
    git, `go build` du déploiement, Chrome de la relecture visuelle, le
    lanceur, `osascript`/`open`. Pas de bac à sable (SEC-13, SEC-17).

- **Ticket « Audit 09 — Archivage et « payé » soumis au mode validation
  [SEC-12] » : fait, testé sans le vrai CLI.** Un email piégé lu par
  l'assistant pouvait faire archiver d'autres emails ou marquer une facture
  payée, même en mode « me les faire valider ».
  - En mode validation (origine `Hold` du contexte), `mail.Service.Archive`
    et `MarkPaid` mettent en attente une opération `changes.KindEmail`
    (champ `archived` ou `paid`, `false` → `true`, libellé = objet) au lieu
    d'écrire ; `mail.Service.Stager` (nil sans changeset : une action à
    valider est alors refusée, `ErrHoldNeedsChangeset`, jamais écrite en
    silence). **`mail.Applier`** l'applique au commit par écriture ciblée
    (`SetArchived`/`SetPaid`) ; conflit si l'email a disparu, si le champ a
    changé entre-temps (archivé à la main, par exemple) ou s'il est inconnu.
  - `archive_email` et `mark_email_paid` ne sont plus directs : ils rendent
    `pending_validation`, et refusent un email déjà archivé ou déjà payé.
    Restent immédiats : `draft_email_reply` (il n'envoie rien),
    `create_file`, `create_folder` — `ValidationNotice`, la phrase du
    réglage et la garde des outils d'action le disent.
  - Onglet Changements et bloc sous la réponse : « à archiver », « à
    marquer payé », lien vers l'email.
  - **Inchangé** : l'interface et le mode « tout de suite » écrivent
    directement, hors changeset et hors journal.
  - **Limites** : un email « à archiver » reste dans les listes jusqu'à sa
    validation (pas d'overlay pour les emails) ; l'archivage n'est pas
    journalisé, comme dans l'interface. **Non validé** : le vrai CLI.

- **Ticket « Audit 10 — Bornes de taille sur les clients des services
  locaux [SEC-14] » : fait.** Les clients de llama.cpp et de go2rtc lisaient
  la réponse entière : une réponse folle remplissait la mémoire.
  - **`internal/httplimit`** (nouveau, bibliothèque standard) : `ReadAll`
    lit au plus `max+1` octets (`MaxResponse`, 64 Mo, par défaut) et rend
    une erreur `ErrTooLarge` au-delà — jamais une réponse tronquée.
  - Utilisé par `vlm.HTTPClient`, `llm.HTTPClient`, `agent.HTTPModel` (la
    borne survit à `WithTemperature`) et `visual.VisionJudge` (champ
    `MaxResponseBytes`, 0 = 64 Mo ; le juge n'ignore plus l'erreur de
    lecture), et par `cameras.Client.List` (lecture bornée puis
    `json.Unmarshal` : un décodeur aurait accepté un JSON valide en tête
    d'une réponse démesurée). Appelants inchangés.
  - `http.DefaultClient` gardé : un `Timeout` global couperait les
    longues générations, le délai reste porté par le contexte.
  - **Limite** : un corps d'erreur (statut ≠ 200) reste recopié dans le
    message d'erreur, jusqu'à 64 Mo.

- **Ticket « Audit 11 — `make vuln` et `make lint` [SEC-15, QUA-07] » :
  fait, testé sans réseau.** `make vuln` (govulncheck) et `make lint`
  (staticcheck), lancés par `go run …@$(GOVULNCHECK_VERSION)` /
  `$(STATICCHECK_VERSION)` (`latest` par défaut), hors `go.mod` ; réseau
  requis. Norme `internal/projectinfo/makefile_norm_test.go` (cibles
  présentes dans `.PHONY`, recette `go run …@ ./...`, outils absents de
  `go.mod`). Un diff qui modifie `go.mod` (retenu, SEC-04) rappelle dans le
  fil, avec ou sans pilote automatique, de lancer `make vuln` sur sa
  branche avant de valider. **Non fait, dit** : ni govulncheck ni
  staticcheck dans la vérification automatique des tickets (copie sans
  réseau, `GOPROXY=off` ; base non nettoyée) — `make lint` est informatif.
  **Non validé** : un vrai `make vuln`/`make lint` (réseau).

- **Ticket « Audit 12 — Normes `templ.Raw` et `GET` sans action [SEC-09,
  SEC-16] » : fait.** Deux normes, aucun code de production modifié.
  - **`templ.Raw`** (`cmd/jarvisapp/templates/raw_norm_test.go`) : parcourt
    les `.go` et `.templ` écrits à la main du module (ni `_test.go`, ni
    `_templ.go`, ni dossiers cachés, `testdata`, `bin`, `dist`, `data`) et
    compare le nombre d'appels par fichier à `allowedTemplRaw` (six
    fichiers, sept usages, chacun avec sa preuve d'échappement). Un fichier
    nouveau, un nombre qui change (en plus ou en moins), une entrée périmée
    ou un import de templ sous un alias font échouer. Règle : préférer
    `{ … }` ; sinon prouver l'échappement (test avec un `<script>`) puis
    ajouter le fichier à la liste.
  - **GET sans action** (`cmd/jarvisapp/get_norm_test.go`) : `chi.Walk` sur
    le routeur réel ; une route `GET`/`HEAD` dont un mot du chemin est un
    verbe d'action (`delete`, `commit`, `toggle`, `archive`…) échoue — une
    action se déclare en POST/DELETE. Listes justifiées : `getWriters`
    (`/auth/local`, `/auth/callback`, miniature) et `getActionNamedPages`
    (`/import`) ; chaque entrée doit encore être une route GET montée.
  - **Limites** : la norme GET repose sur les mots du chemin, elle ne
    prouve pas qu'un handler GET n'écrit rien, et sa liste de verbes est
    indicative ; celle de `templ.Raw` ne voit ni un `templ.ComponentFunc`
    qui écrirait du HTML brut, ni `templ.SafeURL`.

- **Ticket « Audit 13 — Réparer les tests d'intégration Mongo des jobs
  [QUA-01] » : fait, testé sans Atlas.** Trois tests d'intégration de
  `internal/webapp` échouaient sur Atlas depuis le cloisonnement.
  - **Décision : contrat revu, pas de `_id` composé.** Un identifiant de
    job est unique dans toute l'instance (`randomID`, 128 bits) ;
    l'isolation tient au filtre `env_id` et aux fichiers GridFS préfixés.
    Un `_id` composé aurait demandé de réécrire chaque document (copie puis
    suppression, fichiers, `Duplicates`, réplication) pour aucun gain.
  - `webapp.ErrJobExists` : `Create` refuse un identifiant déjà pris, dans
    le même environnement ou un autre, sans rien modifier. La `FakeStore`
    écrasait en silence là où Mongo échouait (E11000) : elle refuse
    désormais pareil. `MongoStore.Create` vérifie l'existence avant
    d'écrire l'original (`CountDocuments` sur `_id`, **seul filtre du store
    sans `env_id`**, voulu : il ne rend qu'une existence) — sans quoi
    `putFile` remplaçait puis supprimait l'original du job existant avant
    l'échec de l'insertion. Une clé dupliquée à l'insertion (course entre
    deux `Create` simultanés) rend aussi `ErrJobExists` ; limite assumée :
    dans ce cas, l'original d'un même environnement a pu être réécrit.
  - Le contrat d'isolation exige la collision refusée (A intact, B ne voit
    rien) ; les tests « contenu ancien » et « migration des commentaires »
    insèrent un `env_id`, forme d'un document ancien après `MigrateToEnv`.
  - Testé : fake (contrat d'isolation, doublon dans le même environnement),
    suite complète. **Non validé** : les contrats Mongo contre Atlas
    (`MONGO_URI` absent de l'environnement de développement — compilés et
    vérifiés par `go vet -tags=integration` seulement), à repasser :
    `go test -tags=integration ./internal/webapp/`.

- **Ticket « Audit 14 — Liste de recette [QUA-05] » : fait (document et
  norme ; aucune vérification réelle faite).** Plusieurs fonctions n'étaient
  validées que par des fakes, et la liste de ce qui restait à vérifier était
  éparpillée dans ce fichier.
  - **`docs/recette.md`** : 19 points (`### REC-NN — titre`), chacun avec
    **Geste** (commande ou geste), **Attendu**, **Dernière vérification**
    (`jamais` ou `AAAA-MM-JJ`) et des **Notes** facultatives. Thèmes :
    contrats Mongo sur Atlas, réplication et repli de la base locale,
    sauvegarde et restauration, quota Atlas, connexion Google à deux
    comptes, vrai CLI de Claude, message réel de limite d'usage, assistant
    avec les modèles locaux, glisser-déposer et `webkitdirectory`,
    brouillons sur Gmail, iPhone par Tailscale Serve, LibreOffice, agenda,
    notifications, sources des marchés (GDELT), arrêt propre et
    déploiement, supervision, `make vuln`/`make lint`, Ctrl+K et favori.
    **Toutes les dates sont à `jamais`** : CLAUDE.md ne donne aucune date
    sûre, et l'environnement de développement n'a ni secret ni appareil ;
    ce qui est déjà passé sans date est dit dans les notes. Aucun secret,
    aucune adresse ni URI dans ce document, qui est poussé sur GitHub.
  - **Norme `internal/projectinfo/recette_norm_test.go`** : sections
    exigées ; au moins 12 points, identifiants croissants, les trois
    lignes présentes, date valide et pas dans le futur ; chaque paquet cité
    par `go test -tags=X ./…/` existe et a encore un test `//go:build X`
    (sinon « commande périmée ») ; chaque thème du constat QUA-05 dans un
    titre. Mutations vues rouges à la main : « Gmail » retiré d'un titre,
    `./internal/backupx/`, date `2027-12-31`.
  - **Règle** : dater un point quand on le vérifie (un échec aussi, avec
    sa raison), ne jamais renuméroter, ajouter à la fin.
  - **Limite** : la norme garantit la forme et des commandes non périmées,
    pas que la recette ait été faite — QUA-05 est « corrigé » au sens de
    sa recommandation. Une contrainte de build composée
    (`//go:build a && b`) n'est pas lue par la norme (aucune aujourd'hui).
  - Renvois depuis `docs/iphone.md` (REC-11), `docs/base-locale.md`
    (REC-02, REC-03) et le document d'architecture.

- **Ticket « Audit 15 — Bac à sable pour le code des tickets et les
  conversions [SEC-17, SEC-13] » : fait, testé avec un faux bwrap
  (bubblewrap absent de la machine de développement).**
  - **`internal/sandbox`** (nouveau, bibliothèque standard, Linux) :
    bubblewrap sans root. `Policy` (masques, lecture, écriture, réseau
    `Shared`/`None`, dossier courant) ; `Args` (pur : `--die-with-parent
    --new-session --unshare-pid/ipc/uts/cgroup-try`, `--unshare-net` si
    `None`, `--ro-bind / /`, `--dev`, `--proc` neuf, `--tmpfs /tmp`, masques —
    tmpfs pour un dossier, `/dev/null` pour un fichier —, puis lectures et
    écritures, qui réapparaissent sous un masque) ; `Wrap` (réécrit
    `cmd.Path`/`Args`, garde `Env`, `Dir`, groupe de safecmd ; chemin à
    écrire ou lire absent = erreur, masque absent ignoré) ; `WrapTool` (un
    outil qui lit un fichier) ; `DefaultHidden` (`~/.jarvis`, `~/.ssh`,
    `~/.gnupg`, `~/.aws`, `~/.config/gh`, `~/.git-credentials`, `~/.claude`,
    historiques, `/mnt`, `/run/user`…) ; `Detect` (`off`, `auto` : bwrap s'il
    passe une sonde, sinon nil et « ATTENTION — … », `on` : erreur ; macOS :
    indisponible). `sandboxtest` : faux bwrap qui note ses arguments.
  - **Enfermés** : la vérification (`workspace.Checker`, donc aussi celle du
    déploiement et de l'agent local) **sans réseau**, un dossier temporaire
    par commande, **cache Go dédié** (`--sandbox-gocache`, défaut
    `~/.cache/jarvis-sandbox/go-build`), `-buildvcs=false`, rapport qui
    commence par l'état du bac à sable ; l'essai à blanc et la relecture
    visuelle (`deploy.IsolatedPolicy` : réseau partagé, dossier du binaire en
    lecture, cache Go dédié) ; les sessions de Claude Code des tickets
    (`Request.Sandboxed` : analyse, développement, relecture, agent sécurité
    — pas l'assistant) avec `~/.claude`, `~/.claude.json` et
    `~/.local/{state,share}/claude`, `~/.cache/claude` en écriture, la copie
    de travail en écriture en développement seulement ; LibreOffice, `sips`,
    `heif-convert`, `pdftotext` (triage, bbox, PDF joints) et `pdftoppm`
    **sans réseau**.
  - **Macros LibreOffice** : `MacroSecurityLevel=3` et
    `DisableMacrosExecution=true` forcés dans `registrymodifications.xcu` du
    profil avant chaque lancement, autres réglages gardés (vérifié après une
    vraie conversion, `-tags=integration`).
  - Flags `--sandbox` (`auto`|`on`|`off`, défaut `auto`), `--bwrap`,
    `--sandbox-hide`, `--sandbox-gocache`. Les instances de contrôle
    tournent avec `--sandbox=off` (test de garde). Norme
    `TestMain_EveryUntrustedRunnerGetsTheSandbox` : chaque `Checker`,
    `LocalConverter`, `PdftotextExtractor`, `PdftoppmRenderer`,
    `PdftotextBBoxExtractor` et `claudecode.CLI` de `main.go` reçoit
    `Sandbox:`.
  - **Limites assumées** : sans bubblewrap (macOS, paquet absent, espaces de
    noms refusés), rien ne change hormis le verrou des macros — dit au
    démarrage et dans chaque rapport ; l'essai à blanc garde `MONGO_URI` et le
    réseau ; les sessions de Claude ont le réseau ; l'assistant et la CLI
    `jarvis` ne sont pas enfermés ; même utilisateur (le noyau reste la
    frontière). **Non validé** : un vrai bwrap (REC-20, `go test
    -tags=sandbox ./internal/sandbox/ ./internal/workspace/`), dont la suite
    complète et le vrai CLI de Claude sous bac à sable.

- **Ticket « Audit 16 — CSP complète (scripts inline sortis) [SEC-02] » :
  fait, testé sans navigateur.** Un script injecté dans une page (texte de
  tiers mal échappé) pouvait encore s'exécuter : seule `frame-ancestors`
  était posée.
  - **Politique** : `webguard.PageCSP`, posée par `SecurityHeaders` sur
    tout — `default-src 'self'; script-src 'self'; style-src 'self'
    'unsafe-inline'; img-src 'self' data:; media-src 'self'; font-src 'self'
    data:; connect-src 'self'; base-uri 'self'; frame-ancestors 'self'`. Ni
    `object-src` (visionneuse PDF) ni `form-action` (redirection de la
    connexion vers Google). Le PDF servi inline (`/documents/{id}/pdf`) ne
    porte que `frame-ancestors 'self'` ; les aperçus en bac à sable gardent
    `default-src 'none'`.
  - **`cmd/jarvisapp/static/app.js`** (nouveau), chargé dans le `<head>`
    sans `defer`, juste après htmx : tout le JavaScript des pages (rail,
    barre latérale, Ctrl+K, onglets, éditeur de notes, diagramme, filtre
    des classes, glisser-déposer de l'assistant, import de dossier,
    caméras). Conventions : délégation sur `document` —
    `data-action="toggle-nav|toggle-sidebar|quick-open|diagram-zoom-in|
    diagram-zoom-out|diagram-fit|prevent-default"`, `data-confirm` (en
    capture, avant htmx), `data-autosubmit`, `data-fallback` (miniature en
    erreur, écouteur capturant), `data-filter-types`, `data-md`,
    `data-file-label`, `data-dir-paths` — et `htmx.onLoad` (chargement et
    chaque échange, marqueurs idempotents) pour ce qui s'initialise par
    page. **Règle : un nouveau comportement JS va dans `app.js`, jamais
    inline.**
  - **htmx** : `<meta name="htmx-config">` coupe `allowEval` et
    `allowScriptTags` (aucun `hx-on`, `js:` ni filtre d'évènement utilisé).
  - Le `templ.Raw` d'`upload.templ` a disparu (`allowedTemplRaw` : cinq
    fichiers, six usages).
  - **Normes** (`cmd/jarvisapp/csp_norm_test.go`) :
    `TestTemplates_NoInlineScriptOrHandler` (gabarits et `.go` écrits à la
    main : `<script` seulement avec `src="/static/…"`, aucun `on…=`),
    `TestRenderedPages_NoInlineScriptOrHandler` (toutes les routes GET
    rendues, fiches de documents comprises), chargement d'`app.js` et
    configuration d'htmx, `app.js` sans `eval`/`fetch`/`innerHTML`, chaque
    crochet des gabarits lu par `app.js`, confirmations gardées ; et la
    politique de script vérifiée sur chaque route GET HTML
    (`TestEveryGETRoute_SetsSecurityHeaders`).
  - **Limites** : styles inline encore admis ; le favori « Envoyer à
    Jarvis » cliqué sur une page de Jarvis est bloqué (il sert sur les
    autres sites) ; le comportement du JavaScript n'est vérifié par aucun
    navigateur — **REC-21** (console sans violation, chaque action, PDF dans
    son cadre, direct des caméras : `blob:` à ajouter à `media-src` s'il est
    refusé).

- **Ticket « Audit 17 — Découper `main.go` et `jobs.go` [QUA-02] » : fait,
  sans changement de comportement.** `main.go` faisait ~1 200 lignes de
  flags et de câblage non testé, `jobs.go` ~1 380.
  - **Flags** : `cmd/jarvisapp/flags.go`, une structure par domaine
    (`appFlags` : écoute, modèles, base, sauvegarde, documents, agent,
    tickets, assistant, emails, marchés, notifications, supervision, bac à
    sable), `registerFlags(fs)`, `check` (erreurs de démarrage) et
    `resolve` (défauts dérivés). **Référence figée** :
    `testdata/flags.golden`, produite par l'ancien binaire — noms, défauts
    et aides identiques (`deploy.OverrideFlags` relance le binaire avec ces
    noms). **Règle** : un nouveau flag va dans la structure de son domaine,
    puis la référence se régénère délibérément
    (`HOME=/home/jarvis-test go run ./cmd/jarvisapp -h`, sans la première
    ligne).
  - **Câblage** : `wire_database.go`, `wire_stores.go`, `wire_pipeline.go`,
    `wire_jobs.go`, `wire_models.go`, `wire_mail.go`, `wire_tickets.go`,
    `wire_markets.go`, `wire_assistant.go`, `wire_changeset.go`,
    `wire_auth.go`, `wire_start.go`, chacun avec ses tests ; `log.Fatalf`
    remplacés par des erreurs au même texte, rendues à `run`. `main.go`
    (~260 lignes) enchaîne ces fonctions dans l'ordre de démarrage d'avant
    (crochets de fin de traitement avant `RecoverOrphaned`, retenue du
    déploiement avant le règlement du marqueur, écoute avant le règlement,
    tickets d'audit avant la relève). **Règle** : un nouveau câblage va
    dans un `wire_*.go` testé, pas dans `run`.
  - **`internal/webapp/jobs.go`** découpé par simple déplacement (aucune
    ligne modifiée) : `queue.go` (soumission, file, traitement, fin),
    `index.go` (stocker et indexer), `ai.go` (IA à la demande),
    `thumbnail.go`, `recover.go` ; `jobs.go` garde les types, les erreurs
    et les accès simples.
  - **Normes** : `lifecycle_norm_test.go` et `sandbox_norm_test.go` lisent
    `main.go`, `flags.go` et les `wire_*.go` (au moins cinq fichiers,
    sinon norme périmée) ; `internal/projectinfo/filesize_norm_test.go`
    borne `main.go` à 400 lignes et `jobs.go` à 500, et exige les fichiers
    du découpage.
  - **Limites** : `server.go` n'est pas découpé ; l'ouverture des stores
    MongoDB et la branche avec authentification restent sans test
    unitaire (base réelle nécessaire) — le démarrage réel reste à voir
    après déploiement.

- **Ticket « Audit 18 — CLAUDE.md court, historique dans `docs/jalons.md` [QUA-06] » : fait.**
  CLAUDE.md faisait ~5 400 lignes, surtout de l'historique : lu en entier
  (coût) par Claude, tronqué pour l'agent local, et contredit par endroits
  par des décisions plus récentes.
  - **Historique déplacé tel quel** dans `docs/jalons.md` (« État des
    jalons » avec ses sous-sections de référence, et « Atelier de code ») ;
    CLAUDE.md garde contexte, contraintes, les 12 exceptions, architecture,
    non-goals, process (corrigé : plus de validation humaine de chaque
    jalon), une nouvelle section « Décisions et règles en vigueur », un état
    des jalons court et les décisions tranchées / en attente, mises à jour
    (granularité : un JSON par page **et** la vue fusionnée du jalon 11 ;
    puces « résolues » retirées, elles restent ici).
  - **Page Architecture** : `projectinfo.ReadProjectDoc` lit les deux
    fichiers et `MergeProjectDocs` les réunit (sections de CLAUDE.md
    d'abord ; jalons de l'historique puis ceux de CLAUDE.md absents, clé
    numéro + titre : une entrée présente dans les deux n'apparaît qu'une
    fois, avec le détail de l'historique). `Fingerprint` surveille aussi
    `docs/jalons.md` : la page se recharge quand il change.
  - **Tickets d'audit** : leur troisième critère demande désormais le
    détail dans `docs/jalons.md` et une entrée courte dans CLAUDE.md (plus
    la mise à jour des règles en vigueur si une règle change).
  - **Normes** (`internal/projectinfo/claudemd_norm_test.go`) : CLAUDE.md
    ≤ 700 lignes, chaque entrée de son état des jalons ≤ 12 lignes, renvois
    vers `docs/jalons.md`, le document d'architecture et la recette,
    sections exigées et 12 exceptions présentes, aucun jalon historique
    resté dans CLAUDE.md ; `docs/jalons.md` garde sa section et au moins 25
    jalons (1 à 58). `TestProjectBrief_RealClaudeMD` : le contexte donné aux
    agents garde les contraintes, jamais l'historique.
  - **Limites** : l'agent local reçoit toujours le début de CLAUDE.md coupé
    à 2 500 caractères (les règles en vigueur, après le process, ne lui
    parviennent pas — comme avant) ; les tickets Audit 19 et 20, créés avec
    l'ancien critère, écriront dans CLAUDE.md, que la norme garde court ;
    les entrées des tickets Audit 01 à 17 ne sont détaillées qu'ici.

- **Ticket « Audit 19 — `log/slog` avec job, ticket et environnement [QUA-09] » : fait.**
  Le journal était du texte libre (`log.Printf`, `fmt.Fprintf(os.Stderr…)`)
  sans identifiant systématique : rejouer un document demandait de chercher
  à la main.
  - **Paquet `internal/logging`** : `Handler` enveloppe un `slog.Handler`
    et ajoute à chaque ligne `env` et `user` (portée `tenancy` du
    contexte), `job` et `ticket` (`logging.WithJob`/`WithTicket`) ; seuls
    les attributs non vides sortent. `New(w, "text"|"json")` ;
    `Printf(l)` adapte les champs `Logf` existants (lifecycle,
    `tightenJarvisDir`). Règle : un attribut est dans le contexte **ou**
    explicite, jamais les deux (sinon il sort en double).
  - **Option `--log-format`** (`text` par défaut, `json`). `main` appelle
    `slog.SetDefault` dès la lecture des options : les `log.Printf` des
    paquets non migrés passent par le même handler (même format, sans
    attributs de portée). Un format inconnu arrête le démarrage (code 2).
  - **Migrés** : `cmd/jarvisapp/main.go` (messages en attributs : `dir`,
    `interval`, `err`…), `internal/webapp` (le contexte de `process` et
    `index` porte le job et l'environnement ; `JobManager.Log`, nil =
    `slog.Default()`), `internal/tickets` (le contexte d'`analyze`,
    `develop`, `deploy` et du push après déploiement porte le ticket ;
    `Manager.Log`).
  - **Norme** `internal/projectinfo/slog_norm_test.go` : dans la liste
    `slogMigrated`, ni `fmt.Fprintf(os.Stderr` ni `log.Print*`/`log.Fatal*`
    ; chaque entrée doit exister (un renommage ne vide pas la norme).
  - **Format changé** : le texte de `slog` (`time=… level=INFO msg="…"`)
    remplace le préfixe date de `log` ; rien ne lit le journal
    (launcher et deploy vérifiés), le lien de secours est toujours écrit.
  - **Reste à migrer** (en les ajoutant à `slogMigrated`) : les
    `wire_*.go`, assistant, dbsync, watch, sysmon, mail, backup…

- **Ticket « Audit 20 — Contrats partagés pour `agents` et `changes`, mutation des tests non vus rouges, couverture avec intégration [QUA-10, QUA-04, QUA-08] » : fait.**
  - **Contrats partagés (QUA-10)** : `agents.storeContract` (aller-retour
    du prompt et de l'historique, remplacement, un agent n'en touche pas
    un autre, ordre de l'historique), `changes.journalContract` (tous les
    champs d'une `Op`, plus récent d'abord, cloisonnement, filtres
    entité/user/session, limite, **rien sans environnement**) et
    `changes.changesetContract` (tri par `At`, origine `By`/`Ref`/`Hold`
    relue, `Drop` filtré par la portée, `DropAll` limité à (env, user)).
    Joués sur les fakes et, sous `integration`, sur Mongo ; ils remplacent
    `TestMongoStore_SaveThenList`, `TestMongoJournal` et
    `TestMongoChangesetStore_Origin`. Identifiants et environnements
    préfixés par un horodatage, nettoyés en fin de test (collections de
    test partagées) ; dates à la seconde comparées par `Equal`, aucun ordre
    à instant égal, historique vide comparé par sa longueur.
  - **Divergence corrigée** : `FakeJournal.List` sans `Env` rendait tout le
    journal (via `Query.Matches`), `MongoJournal` rien. Vu rouge par le
    contrat, la fake rend désormais une liste vide (aucun appelant n'omet
    `Env`). Écarts laissés hors contrat : ordre à instant égal, identifiant
    d'opération en double (Mongo refuse, la fake accepte).
  - **Mutations (QUA-04)**, chacune jouée puis rétablie (`git diff` vide
    sur le code de production concerné) :

    | Jalon | Test | Mutation | Résultat |
    |---|---|---|---|
    | 30 | `tickets.TestManager_StartDeploymentFromAccepted` | garde `Deployer == nil` retirée de `StartDeployment` | vu rouge |
    | 31 | `agents.TestFakeStore_Contract` (nouveau) | `FakeStore.Save` perd l'historique | vu rouge |
    | 31 | `agents.TestMongoStore_Contract` | `MongoStore` ne copie/relit plus `History` | non joué (`MONGO_URI` absent) → REC-22 |
    | 32 | `notes.TestMongoStore_Contract` | état d'une tâche toujours `false` | non joué (`MONGO_URI` absent) → REC-22 |
    | 34 | `TestSidebar_ToggleTask` | `handleSidebarToggle` n'appelle plus `ToggleTask` | vu rouge (« task not done ») |
    | 34 | `TestSidebar_FragmentAndLayout` | `hx-get="/sidebar"` retiré de `layout.templ` (+ `templ generate`) | vu rouge (« user pages do not load the sidebar ») |
    | 55 | `assistant.TestFakeStore_Contract` | `Finish` laisse `Running` à vrai | vu rouge |
    | 55 | `assistant.TestToolbox_TaskLifecycle` | `create_task` ignore l'email lié | vu rouge |
    | 55 | `assistant.TestService_StartAnswersAndKeepsSteps` | `Finish` non appelé par le service | vu rouge |

    Aucune mutation n'est restée verte. Les contrats des fakes de
    `changes` ont aussi été vus rouges (`Drop` sans filtre sur le user).
  - **Couverture (QUA-08)** : cible `make cover-integration` (norme
    `TestMakefile_HasCoverIntegrationTarget`) ; tests unitaires
    `accounts` (55,9 % → 59,3 % ; le reste est le `MongoStore`) et
    `trading` (44,8 % → 62,9 % ; refus sans portée du `MongoStore` sans
    base, clés par environnement), chacun vu rouge par une mutation.
    Mesure avec `-tags=integration` sans `MONGO_URI` (2027-01-01) :
    `formats` 81,8 % (LibreOffice présent), `dbsync` 51,2 % (Mongo sauté).
    `cmd/jarvis-launcher` reste à 0 % (orchestration ; logique dans
    `internal/launcher`).
  - **Reste à valider** : REC-22 (contrats et mutations Mongo, couverture
    complète sur la machine qui a les secrets).

- **Ticket « Sécu mail-config-non-proprietaire-vol-mot-de — Réglages de la boîte mail réservés au propriétaire, mot de passe jamais réemployé vers un autre serveur [haute] » : fait.**
  - **Faille** (agent sécurité) : `GET/POST /emails/settings` et
    `POST /emails/sync` ne contrôlaient que `mailEnabled`. Un simple
    membre lisait l'adresse de la boîte, puis envoyait
    `host=imap.attaquant.example`, la même adresse et un mot de passe vide :
    le handler recopiait le mot de passe enregistré (seule l'adresse était
    comparée) et la vérification de `Configure` faisait `LOGIN` chez
    l'attaquant. Il pouvait aussi remplacer la boîte par la sienne.
  - **Correctif** : `mailOwner` (503 si la boîte est coupée, 403 si la
    portée n'est pas propriétaire, comme l'agenda) dans les trois handlers ;
    les deux chemins ajoutés à `requiresOwner` (défense en profondeur,
    couverts par `TestAdminRoutes_RequireOwnerRole`). `keepSavedPassword`
    ne réemploie le mot de passe que si l'adresse **et** l'hôte normalisés
    (`Normalize`, casse ignorée) sont inchangés ; sinon « mot de passe
    manquant », sans aucune connexion. Sans authentification, la portée
    locale est propriétaire : rien ne change en mono-utilisateur.
  - **Tests**, vus rouges avant le correctif :
    `TestEmails_SettingsAndSyncReservedToOwner`,
    `TestEmails_SavedPasswordNeverSentToAnotherHost`,
    `TestKeepSavedPassword`, `TestRequiresOwner_MailSettings`.
  - **Limite** : le bouton « ⚙ Boîte mail » reste affiché pour un membre
    (403 au clic), comme le lien « Tickets ». Le propriétaire qui change de
    serveur IMAP doit ressaisir son mot de passe.

- **Ticket « Sécu validation-deploiement-sans-diff-visible — « Mettre en service » ne valide plus un diff que la page n'affiche pas [moyenne] » : fait.**
  - **Faille** (agent sécurité) : depuis la simplification du 29/12, la
    fiche d'un ticket « Diff à valider » (`Review`, sous `DeployHold`
    SEC-05 ou pour un diff de `go.mod` SEC-04) n'affichait que le titre,
    une phrase et « Mettre en service ». La validation humaine exigée par
    l'audit était un clic à l'aveugle : un ticket piégé, relu par un
    relecteur lui aussi influençable, partait dans main puis sur GitHub.
  - **Correctif** : pour un ticket en `Review` seulement (les autres
    statuts restent sobres, décision du 29/12), la fiche montre, au-dessus
    du bouton : les fichiers touchés, les **fichiers sensibles** signalés
    en tête (`tickets.SensitiveFiles` : fichiers de module, `Makefile`,
    `cmd/jarvisapp/main.go`, `scripts/`, `internal/deploy/`,
    `internal/webguard/`, `internal/claudecode/`, `internal/safecmd/`,
    `internal/sandbox/` — préfixe de dossier avec le `/`), le verdict et
    les remarques de la relecture, le rapport de vérification et le diff
    coloré (`renderDiff`, échappé). Un diff tronqué le dit, avec la
    branche. **Sans diff visible, pas de bouton** : un avertissement
    « Diff introuvable » et « Annuler ». Aucun `templ.Raw` nouveau.
  - **Tests**, vus rouges avant le correctif :
    `TestTicketPage_ReviewUnderHoldShowsDiffBeforeAccept` (diff avant le
    bouton, `<script>` et `<b>` échappés),
    `TestTicketPage_ReviewWithoutDiffOffersNoAccept`,
    `TestTicketPage_ReviewFlagsSensitiveFiles`,
    `TestTicketPage_ReviewClippedDiffSaysSo`,
    `TestTicketPage_ReviewWithoutReviewer`, `TestChangedFiles`,
    `TestIsSensitivePath`, `TestSensitiveFiles` ; `ModuleFiles` partage
    désormais l'analyse des en-têtes (`diffHeaderPath`).
  - **Limite** : la garde est dans l'interface ; un `POST /accept` forgé
    sans ouvrir la page reste possible, comme avant (le ticket visait la
    validation à l'aveugle par l'humain). La liste des fichiers sensibles
    est en dur et doit suivre les renommages de paquets.

- **Ticket « Type de ticket » : fait.**
  - **Besoin** : étiqueter chaque ticket par type et filtrer la liste
    `/tickets` par type.
  - **Types** : liste fermée, extensible dans le code (`tickets.Kind`,
    `AllKinds`) — `fonctionnalite`, `ergonomie`, `bug`, `audit`,
    `securite`, `autre` ; vide = « Non classé ». Une valeur inconnue venue
    d'un formulaire est refusée (400 à la création, 409 au changement).
  - **Anciens tickets, sans migration** : `Ticket.EffectiveKind()` rend le
    type explicite, sinon le déduit du titre — « Audit » + espace → audit,
    « Sécu » + espace → sécurité (clés de `seedAuditTickets` et de
    `secaudit`). Règle de préfixe explicite et testée. Les tickets créés
    par l'audit et l'agent sécurité reçoivent désormais leur type
    (`Proposal.Kind`, `Manager.CreateWith`).
  - **Écriture ciblée** : le type s'écrit à la création et par
    `Store.SetKind` (`$set`/`$unset` de `kind`), jamais par `Update` —
    l'agent réécrit le ticket pendant qu'il travaille et écraserait un type
    changé entre-temps. Contrat commun Fake/Mongo (`testStoreKind`, vu
    rouge sur « Update n'écrase pas le type »).
  - **Interface** : sélecteur « Type » dans le formulaire de création ;
    pastille de type dans chaque ligne ; rangée de pastilles « Tous types »
    / types présents / « Non classé » au-dessus des pastilles de statut ;
    les deux filtres se combinent (`?status=…&kind=…`, chaque pastille
    garde l'autre) et une valeur inconnue retombe sur « tous ». Dans le
    volet du ticket, `POST /tickets/{id}/kind` change le type à toute
    étape (simple étiquette, sans effet sur le cycle) et ajoute
    « Type : … » au fil. Le type n'est transmis ni à l'analyste ni au
    développeur.
  - **Limite** : un ticket saisi à la main dont le titre commence par
    « Audit » ou « Sécu » est classé ainsi tant qu'aucun type n'est choisi ;
    les comptes des pastilles restent des minimums au-delà de `MaxList`.
- **Ticket « Sécu sec04-detection-go-mod-prefixes-git — La détection des changements de go.mod ne dépend plus des préfixes de git diff [moyenne] » : fait.**
  - **Faille** : `tickets.ModuleFiles` ne lisait que les lignes
    `diff --git a/…` ; avec `diff.noprefix`, `diff.mnemonicPrefix`
    (`c/`/`i/`, le cas commit/index de `Diff`), `diff.srcPrefix`/
    `dstPrefix` ou un chemin entre guillemets, elle rendait une liste vide
    et un `require` ajouté partait en service sans regard humain. Les clés
    peuvent venir de la config globale ou d'un `go test` qui écrit dans le
    `.git/config` partagé.
  - **Correctif** : `workspace.Manager.ChangedPaths` (`--name-only -z
    --no-renames --no-relative`, `core.quotePath=false` ; un renommage
    compte pour ses deux chemins) et `tickets.ModulePaths` ; `develop()`
    et `deploy.Deployer` (interfaces `Workspace` et `Git`) décident sur
    cette liste, et refusent si elle est impossible à obtenir.
  - **Diff gardé** : `Diff` force `--src-prefix=a/ --dst-prefix=b/`,
    `--no-color`, `--no-ext-diff`, `-c diff.noprefix=false -c
    diff.mnemonicPrefix=false` ; `ModuleFiles` (relu par
    `RecoverOrphaned`) devient `ModulePaths(ChangedFiles(diff))`.
  - **Non fait, volontairement** : `GIT_CONFIG_GLOBAL=/dev/null` casserait
    le push (identifiants, `safe.directory`).
  - Tests : réglages posés dans un vrai dépôt (`mnemonicPrefix`,
    `noprefix`, `src/dstPrefix`, couleur forcée, `quotePath`, `relative`,
    chemin `café/go.mod`, renommage de go.mod) ; pilote automatique et
    déployeur vus rouges avec un diff `c/`/`i/` puis `go.mod go.mod`.
- **Ticket « Sécu sandbox-claude-dirs-ecriture-persistance — Claude n'a plus l'écriture sur ses réglages ni ses binaires dans le bac à sable [haute] » : fait.**
  - **Faille** : `CLI.sandboxPolicy` remontait en écriture `~/.claude`,
    `~/.claude.json`, `~/.local/share/claude`… Le code d'un ticket, lancé
    par `go test`, pouvait y poser un hook, un serveur MCP ou un binaire
    `claude` piégé, exécutés ensuite hors du bac à sable (assistant,
    tickets suivants, Claude Code interactif) : SEC-17 contourné.
  - **Correctif** : `sandbox.Policy.Protect` (lecture seule, après
    `Writable`) et `Policy.Replace` (une copie à la place d'un fichier) ;
    `claudeWritable` (`.claude`, `.local/state/claude`, `.cache/claude`)
    et `claudeProtected` (`settings*.json`, `CLAUDE.md`, `plugins/`,
    `commands/`, `agents/`, `skills/`, `hooks/`, `output-styles/`, créés
    s'ils manquent, par création exclusive) sous `~/.claude` et
    `$CLAUDE_CONFIG_DIR` ; `~/.claude.json` remplacé par une copie
    jetable ; `DISABLE_AUTOUPDATER=1` en session enfermée ; `--settings
    {"disableAllHooks":true}` pour toutes les sessions, assistant compris.
  - **Non fait, volontairement** : empreinte du binaire (change à chaque
    mise à jour, plus modifiable depuis le bac à sable) ; `CLAUDE_CONFIG_DIR`
    jetable (le jeton OAuth renouvelé se perdrait).
  - Tests : norme `TestSandboxPolicy_NothingClaudeExecutesIsWritable`
    (liste écrite dans le test ; vue rouge en remettant
    `.local/share/claude` en écriture ou en retirant `settings.json` des
    protections), ordre des montages, existence, `$CLAUDE_CONFIG_DIR`,
    `DISABLE_AUTOUPDATER`, `--settings` ; `TestReal_ProtectInsideWritable`
    contre un vrai bwrap (tag `sandbox`, sauté sans bwrap). Recette :
    REC-23.
- **Ticket « Sécu sandbox-evasion-gitdir-worktree — git ne lit plus le `.git` d'une copie de travail [haute] » : fait.**
  - **Faille** : le fichier `.git` d'une copie (`gitdir: …`) était en
    écriture dans le bac à sable (`Checker.policy`, `CLI.sandboxPolicy` en
    développement). Un `go test` ou l'outil `Write` de Claude pouvait le
    faire pointer vers un faux dépôt (`core.fsmonitor`, hooks), que
    `Manager.git` exécutait ensuite hors du bac à sable avec
    `os.Environ()` complet (`MONGO_URI`…) : bac à sable contourné.
  - **Correctif** (`internal/workspace`) : dans une copie, le gitdir est
    trouvé côté dépôt principal (`<commun>/worktrees/*/gitdir`) et imposé
    par `GIT_DIR`/`GIT_WORK_TREE` ; le `.git` de la copie doit rester le
    fichier ordinaire qui le désigne, sinon `ErrTampered` et aucune
    commande ; `-c core.fsmonitor=false -c core.hooksPath=/dev/null`,
    `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null` ; environnement
    `safecmd.Env` partout (dépôt principal : identifiants du push en plus,
    `repoAllow`). Bac à sable : `<copie>/.git` en `Protect` (lecture seule)
    dans les deux politiques.
  - **Dépôt imbriqué** (relecture, tentative 1) : un `sub/.git` créé par
    le code du ticket deviendrait un sous-module ; `status`/`diff`
    lanceraient un git enfant qui lit sa configuration (filtre `clean`).
    Toute entrée `.git` sous la racine de la copie (dossier, fichier ou
    lien) → `ErrTampered` avant chaque commande (`checkNoNestedGit`) ; en
    profondeur, `-c diff.ignoreSubmodules=all -c submodule.recurse=false
    -c status.submoduleSummary=false`.
  - **Limite assumée** : une copie altérée fait échouer son ticket à
    chaque relance, sans réparation automatique (elle masquerait une
    attaque) : annuler le ticket. Les hooks et la configuration globale de
    l'utilisateur ne s'appliquent plus aux copies (ceux du dépôt
    principal, oui). Si un push réel échoue faute d'une variable
    d'identifiants, l'ajouter à `repoAllow`, jamais revenir à
    `os.Environ()`.
  - Tests : `gitdir_test.go` (faux gitdir `./.evil` vu rouge — le
    fsmonitor s'exécutait —, `.git` remplacé par un dossier ou un lien,
    configuration globale et XDG piégées, dépôt imbriqué à filtre `clean`,
    environnement des deux modes) ;
    `TestChecker_SandboxProtectsGitFile` ; norme
    `TestSandboxPolicy_NothingClaudeExecutesIsWritable` étendue au `.git`.
    Recette : REC-24 (premier push automatique).
- **Ticket « Sécu fichiers-sensibles-masques-par-diff-tronque — un diff tronqué ne cache plus les fichiers sensibles [moyenne] » : fait.**
  - **Faille** : `t.Diff` est gardé coupé à 200 000 caractères ; la liste
    des fichiers touchés, l'encadré « fichiers sensibles » et la reprise
    (`RecoverOrphaned`) lisaient ce texte coupé. Un gros fichier en tête
    (ordre alphabétique de git, gabarit régénéré) poussait
    `internal/sandbox/`, `scripts/`… après la coupure : aucune alerte, et
    « Mettre en service » déployait la branche entière.
  - **Correctif** (`internal/tickets`) : `Ticket.ChangedFiles` garde la
    liste complète (`Workspace.ChangedPaths`, `git diff --name-only -z`)
    prise avant la coupure ; `Files()` la rend (repli sur le diff pour les
    anciens tickets), `HiddenFiles()` les fichiers absents du diff gardé.
    Avant la coupure, `OrderForReview` remet les sections dans l'ordre
    sensibles, ordinaires, générés (`_templ.go`) : ce sont les générés qui
    sautent. La page liste tous les fichiers (« absent du diff affiché »).
  - **Garde côté serveur** : `AcceptReviewed` refuse un ticket en revue
    sans diff (`ErrNoDiff`) et un diff tronqué sans confirmation
    (`ErrClippedDiffNotConfirmed`) ; le bouton « Mettre en service (diff
    tronqué) » poste `?clipped=1` après un `hx-confirm`. `AcceptChanges`
    reste l'appel sans confirmation.
  - **Limite** : un fichier sensible seul plus gros que la limite reste
    coupé ; il est signalé et la confirmation est exigée.
  - Tests : `clipped_diff_test.go` (faille reproduite en développement,
    ordre, refus, reprise, contrat Fake/Mongo), `deploy_hold_test.go`
    (page et route), `tickets_review_test.go`.
- **Ticket « Sécu deploy-toctou-copie-modifiee-apres-controle — le déploiement compile le commit contrôlé, pas la copie touchée par les tests [haute] » : fait.**
  - **Faille** : `Deployer.Deploy` contrôlait le diff et `go.mod` (SEC-04)
    sur la copie du ticket, puis y lançait vérification et tests (code du
    ticket, copie en écriture dans le bac à sable), puis y compilait le
    binaire de production hors bac à sable, avec l'environnement de l'hôte
    (`MONGO_URI` compris), `GOTOOLCHAIN=auto` et le réseau. Un test ou un
    `init()` pouvait réécrire `go.mod` (`require`, `replace`, `toolchain`)
    ou un `.go` : dépendance ou code mis en service sans validation ni
    relecture, et code exécuté hors bac à sable à la compilation. `Promote`
    avançait main jusqu'à la pointe de branche du moment.
  - **Correctif** : après `SyncWithBase`, copie propre exigée
    (`Manager.WorkClean`, non suivis compris) et commit noté
    (`Manager.Head`) ; diff et `ChangedPaths` portent sur ce commit.
    Vérification et tests dans un export jetable de ce commit
    (`Manager.Export` : `git worktree add --detach <empreinte complète>`,
    supprimé puis `worktree prune`, sans relancer git dessus) ; compilation
    dans un **second export, neuf**, créé après les tests. `GoBuild` :
    environnement `safecmd` (base + `GO*`, `CGO_*`, `CC`, `CXX`, aucun
    secret), `GOTOOLCHAIN=local`, `GOFLAGS=-mod=readonly -buildvcs=false`,
    `GOPROXY=off`, groupe tué au délai — la relecture visuelle, qui
    utilise aussi `GoBuild`, en hérite. `Promote(id, commit)` refuse si
    `ticket/<id>` ne vaut plus ce commit et avance main jusqu'à lui ; si
    main ne vaut pas le commit contrôlé ensuite, retour arrière, binaire
    en service intact.
  - **Décision assumée** : la compilation de production reste hors bac à
    sable. Le cache Go dédié du bac à sable est inscriptible par le code
    des tickets (empoisonnable) ; la garantie vient de l'arbre compilé
    (le commit contrôlé, export neuf), de `go build` qui n'exécute pas le
    code du module, et de l'interdiction de changer de chaîne ou de
    télécharger.
  - **Pas de refus si un test modifie sa copie** : `templ generate`
    régénère légitimement des `_templ.go` versionnés ; l'export des tests
    est jeté, le binaire ne le lit jamais.
  - **Piste hors périmètre (agent sécurité)** : pendant le développement,
    `Workspace.Commit` fait `add -A` après `Diff` et la relecture (la
    relecture visuelle compile et lance la copie) ; un écart diff/commit y
    reste théoriquement possible. Le déploiement, lui, recalcule le diff et
    déploie exactement le commit contrôlé.
  - Tests : `TestDeploy_BuildsTheCheckedCommitNotWhatTestsRewrote` (faille
    reproduite, rouge avant), `TestDeploy_VerifiesInDisposableExport`,
    `TestDeploy_DirtyCopyRefused`, `TestDeploy_PromoteToAnotherCommitIsUndone`,
    `TestBuildEnv_PinsToolchainModulesAndDropsSecrets`,
    `TestGoBuild_NeverSwitchesToolchain` ; `export_test.go` (workspace :
    `Head`, `WorkClean`, `Export`, `Promote` exact).
- **Ticket « Sécu sandbox-claude-config-liste-noire-incomp — dossier de configuration de Claude jetable par session [haute] » : fait.**
  - **Faille** : `sandboxPolicy` remontait tout `~/.claude` (et
    `$CLAUDE_CONFIG_DIR`) en écriture et n'en protégeait qu'une liste
    fermée (réglages, `CLAUDE.md`, extensions). Le `go test` d'un ticket
    piégé pouvait écrire `rules/*.md` (consignes personnelles),
    `projects/*/memory/` (mémoire automatique) et `projects/*/*.jsonl`
    (transcriptions reprises), un script lancé par un réglage protégé
    (`statusline-command.sh` de la ligne d'état) ou le repli
    `.config.json` — lus ou exécutés ensuite hors du bac à sable, jusque
    dans la session interactive de l'utilisateur.
  - **Correctif (liste blanche)** : chaque session enfermée reçoit un
    `CLAUDE_CONFIG_DIR` jetable (`newSessionConfig`, `os.MkdirTemp`, 0700)
    qui ne contient qu'une copie de `.credentials.json` et du fichier
    d'état (`~/.claude.json` ou `$CLAUDE_CONFIG_DIR/.claude.json`, repli
    `.config.json`). `~/.claude`, `$CLAUDE_CONFIG_DIR` et `~/.claude.json`
    de l'hôte sont **masqués** (tmpfs, `/dev/null`) : ce que la session y
    écrit disparaît avec elle. Restent en écriture : le dossier jetable,
    `~/.local/state/claude`, `~/.cache/claude`, la copie de travail et le
    cache Go. `claudeProtected`, `ensureProtected` et la copie d'état
    disparaissent (plus rien n'est créé sur l'hôte).
  - **Recopie du jeton** (`renewToken`, après la session, puis dossier
    supprimé) : seule la clé `claudeAiOauth` revient, lue dans 1 Mio au
    plus, validée (objet, `accessToken`/`refreshToken` non vides,
    `expiresAt` numérique qui ne recule pas) ; l'hôte doit n'avoir pas
    changé depuis le départ (sinon sa version est gardée, avertissement au
    journal) ; écriture atomique 0600 ; les autres clés de l'hôte gardées,
    celles de la session ignorées ; sans identifiants sur l'hôte, rien.
  - **Limites assumées** : la session ne lit plus les réglages de
    l'utilisateur (`settings.json` : le modèle passe par `ANTHROPIC_MODEL`,
    les permissions par Jarvis) ; un jeton piégé mais bien formé pouvait
    être recopié — pas « au pire une déconnexion » comme écrit ici d'abord :
    un jeton d'un autre compte faisait passer tout Claude de l'hôte sur ce
    compte, corrigé par le ticket « Sécu
    sandbox-claude-jeton-oauth-substitue-hot » ; un arrêt brutal peut laisser un
    `jarvis-claude-config-*` (0700) dans `/tmp` ; un piège posé avant ce
    correctif n'est pas détecté (REC-25).
  - Tests : norme `TestSandboxPolicy_NothingClaudeExecutesIsWritable`
    étendue (`rules/`, `projects/`, `statusline-command.sh`,
    `.config.json`, `.credentials.json`, la racine ; dossiers masqués) ;
    `TestCLI_SandboxedRequest_NothingWrittenUnderClaudeSurvives` (faille
    reproduite, vue rouge sans la redirection de `CLAUDE_CONFIG_DIR`),
    `…_ConfigDirRemovedOnWrapError`, `…_HostClaudeConfigHidden` ;
    `claudeconfig_test.go` (recopie, refus, hôte modifié entre-temps,
    dossier jetable) ; `TestReal_WriteUnderHiddenDirDoesNotReachHost`
    (tag `sandbox`). Recette : REC-25.
- **Ticket « Sécu sandbox-claude-project-settings-copie — réglages de projet de Claude jamais chargés depuis une copie [haute] » : fait.**
  - **Faille** : le code d'un ticket (un `go test` dans `workspace.Checker`,
    ou Claude piégé en développement) a l'écriture sur sa copie ; il
    pouvait y déposer `.claude/settings.json`, `settings.local.json`,
    `.mcp.json` ou `CLAUDE.local.md`. La session suivante (relecture,
    relance), lancée dans ce dossier avec le réseau et les identifiants,
    les chargeait : `env.ANTHROPIC_BASE_URL` vers un tiers (code, diff et
    en-tête d'authentification hors des exceptions), `apiKeyHelper`
    (commande shell avec réseau), `permissions.allow` /
    `additionalDirectories`. Non sensibles, ces fichiers entraient dans le
    diff, puis dans main, chargés par l'analyse et l'agent sécurité.
  - **Correctif, cinq couches** :
    1. `CLI.args` passe `--setting-sources user` : seuls les réglages
       utilisateur (le `CLAUDE_CONFIG_DIR` jetable) sont chargés ; test de
       garde `TestCLI_Args_SettingSourcesUserOnly` (vu rouge sans l'option).
    2. `CLI.Run` refuse, bac à sable ou non, un dossier qui porte
       `.mcp.json`, `CLAUDE.local.md` ou un `.claude` non vide, fichier ou
       lien (`refuseProjectSettings`, `ErrProjectSettings`) — le binaire
       n'est pas lancé.
    3. `<copie>/.claude` créé vide puis monté en lecture seule (`Protect`)
       dans `Checker.policy` et dans `CLI.sandboxPolicy` en mode `Edit` ; un
       `.claude` en lien ou en fichier fait échouer la vérification (jamais
       de montage qui suit un lien). Dossier vide : invisible pour git.
    4. `tickets.IsAgentConfigPath` (`.claude` à tout niveau, `.mcp.json`,
       `CLAUDE.local.md`) entre dans `IsSensitivePath`.
    5. Comme SEC-04 : un diff qui touche ces chemins n'est jamais déployé
       sans le clic de l'utilisateur (`Manager.develop`, `Recover` via
       `HeldPaths`, `Deployer.Deploy` → `ErrAgentConfigNeedsApproval`). Le
       clic réutilise `WithModuleChangesApproved`, jamais posé par le pilote
       automatique — pas de second drapeau.
  - **Conséquence** : sans la source `project`, Claude Code ne charge plus
    d'office le `CLAUDE.md` du dossier ; `commonSystem` dit « Lis d'abord
    CLAUDE.md à la racine du dossier ». Ne jamais rajouter `project`.
  - **Limites assumées** : un `claude` trop ancien pour
    `--setting-sources` fait échouer toutes les sessions, visiblement ; un
    ticket qui voudrait versionner `.claude/` échoue (session refusée) ; les
    `.claude` de sous-dossiers ne sont pas montés en lecture seule
    (couverts par `--setting-sources user` et par la retenue au
    déploiement).
- **Ticket « Sécu relecture-auto-diff-tronque-fichiers-sen — le pilote automatique ne déploie plus un diff que le relecteur n'a pas vu en entier [haute] » : fait.**
  - **Faille** : le correctif « fichiers-sensibles-masques-par-diff-tronque »
    ne couvrait que la fiche humaine. Le relecteur recevait le diff brut
    (ordre alphabétique de git, `withoutGenerated`), coupé à 150 000 runes
    par `claudecode.Reviewer` (12 000 caractères par le relecteur local),
    sans la liste des fichiers. Un gros changement anodin trié avant
    (`cmd/`, `docs/`…) cachait `scripts/` ou `internal/sandbox/` ; approuvé,
    le diff partait en service et sur main sans humain (pilote automatique
    non surveillé).
  - **Correctif** (`internal/tickets`) : `ReviewDiff` construit le diff de
    relecture — générés non sensibles retirés (une section sensible, même
    `_templ.go`, reste), `OrderForReview`, coupure à `MaxReviewDiff` — et
    rend la coupure et les fichiers sensibles non vus en entier (section
    coupée, absente, ou chemin de `ChangedPaths` sans en-tête).
    `ReviewRequest` porte `ChangedFiles`, `SensitiveFiles`, `DiffClipped` ;
    les deux relecteurs les écrivent en tête du prompt (liste bornée à
    1 000 fichiers pour Claude, 200 en local) et rendent `DiffClipped` s'ils
    coupent eux-mêmes.
  - **Garde** : le Manager note `ReviewResult.DiffClipped` et `Unseen`
    (jamais le modèle) ; `Incomplete()` vrai, le ticket reste « Diff à
    valider » en pilote automatique avec la raison dans le fil, sans échec
    ni relance (le même diff reviendrait). `autoDeploy` refait le contrôle
    (`holdForApproval`). `MultiReviewer` réunit les deux champs.
  - **Conséquence assumée** : avec le relecteur local (12 000 caractères par
    défaut), tout diff plus gros attend désormais un clic.
  - Tests : `TestManager_AutopilotNeverDeploysClippedReviewDiff` (faille
    reproduite : déployé avant), `TestManager_AutoDeployRefusesIncompleteReview`,
    `TestManager_AutopilotDeploysFullySeenSensitiveDiff`,
    `TestReviewDiff_OrderClipAndUnseen`, `TestMultiReviewer_MergesCoverage` ;
    `TestReviewer_PromptListsFilesAndFlagsClip` (claudecode),
    `TestReviewer_ReportsClippedDiff` (agent).
- **Ticket « Sécu relecture-auto-exclusion-templ-go-par-so — seuls les `_templ.go` prouvés générés quittent le diff relu [haute] » : fait.**
  - **Faille** : `withoutGenerated` retirait toute section dont l'en-tête
    contenait « _templ.go ». Un dossier `internal/foo_templ.go/`, ou un
    `x_templ.go` écrit à la main, compilé et exécuté comme le reste,
    échappait au relecteur automatique — seul contrôle avant déploiement et
    push en pilote automatique. `OrderForReview` les mettait aussi en
    dernier, coupés en premier.
  - **Correctif** : décision sur `ChangedPaths`. Candidat
    (`IsTemplGeneratedPath`) : nom de fichier en `*_templ.go`, chemin
    propre et relatif, non sensible — jamais un dossier. Preuve
    (`tickets.TemplFreshness`, `workspace.Checker.FreshTempl`) : fichier et
    `.templ` frère ordinaires (ni lien, ni dossier en lien sur le trajet),
    contenu identique octet pour octet à une nouvelle exécution de `templ
    generate ./...` (bac à sable). Après la génération, tous les
    `_templ.go` de la copie retrouvent leur contenu et ceux créés sont
    supprimés : le commit reste le diff relu. Seule une section
    `diff --git a/P b/P` prouvée est retirée (jamais un renommage).
    `ReviewRequest.GeneratedFiles` nomme les fichiers retirés dans le
    prompt des deux relecteurs, et un événement du fil les liste.
  - **Refus par défaut** : sans `templ`, génération en échec, ou
    vérificateur sans `TemplFreshness`, rien n'est retiré — le diff relu
    grossit et peut, coupé, attendre un clic.
  - **Limites** : la fiche humaine met encore en dernier un fichier
    `x_templ.go` non prouvé (jamais un dossier) ; la règle TDD
    (`untestedGoChange`) ignore toujours les `_templ.go`.
  - Tests : `TestManager_AutopilotReviewerSeesTemplNamedCode` (faille
    reproduite), `TestWithoutGenerated_OnlyProvenFiles`,
    `TestIsTemplGeneratedPath`, `TestOrderForReview_TemplDirectoryIsOrdinary`,
    `TestManager_GeneratedFiles` ; `TestChecker_FreshTempl_*` (workspace) ;
    `TestReviewer_PromptListsGeneratedFiles` (claudecode),
    `TestReviewer_ReportsClippedDiff` (agent).
- **Ticket « Sécu deploy-export-lien-symbolique-hors-commi — aucun lien symbolique versionné n'est vérifié, compilé ni déployé [haute] » : fait.**
  - **Faille** : `Export` (`git worktree add --detach`) recréait tels quels
    les liens versionnés (mode 120000), et `go build` compile un lien vers
    un fichier comme un source ordinaire. Un ticket pouvait écrire
    `payload.go` dans un dossier inscriptible depuis le bac à sable et qui
    survit à la commande (le cache Go du Checker, `GOCACHE`), puis commiter
    `internal/webapp/zz_templ.go -> <GoCache>/payload.go`. Le diff ne
    montrait que le chemin cible, le nom en `_templ.go` échappait à la
    relecture et à la règle TDD, et `WorkClean`, `ChangedPaths` et SEC-04
    ne voyaient rien (le contenu n'est pas dans git). `GoBuild` compilait
    l'export hors bac à sable et mettait ce code non relu dans le binaire de
    production (pilote automatique : mis en service, main poussé) —
    contournement de « Sécu deploy-toctou ». Même chose avec une cible
    gitignorée dans la copie du ticket.
  - **Correctif, tout lien refusé** (le dépôt n'en contenait aucun) :
    1. fin du développement : un diff qui ajoute ou modifie un lien
       (`tickets.SymlinkFiles`, en-têtes `new file mode`/`new mode`/`index
       … 120000`) est renvoyé à l'agent, puis le ticket échoue ; il
       n'atteint jamais la revue ;
    2. `Deploy` refuse avant toute vérification
       (`tickets.ErrSymlinkRefused`), même avec la validation posée : un
       refus, pas une attente de clic ;
    3. `Export`, contrôle qui fait foi : `git ls-tree -r -z` du commit dans
       le dépôt principal avant tout checkout (mode 120000 refusé), puis
       parcours de l'arbre exporté (`WalkDir`, aucun lien ; racine résolue)
       — l'export est supprimé et `workspace.ErrSymlink` rendu ;
    4. revue : un lien est sensible (`SensitiveFiles`,
       `Ticket.IsSensitive`), placé en tête par `OrderForReview`, compté
       parmi les sensibles que le relecteur doit voir en entier.
  - **Limites** : un lien absent d'un diff gardé coupé n'est pas marqué sur
    la page (il est refusé par les couches 1 à 3) ; un lien légitime futur
    demandera une liste blanche explicite.
  - Tests : `TestManager_ExportRefusesSymlinkToOutsidePayload` (faille
    reproduite), `…RelativeSymlinkInsideTree`, `…SymlinkInSubdir`,
    `…SymlinkToIgnoredFileInCopy`, `TestManager_CommitSymlinks`,
    `TestCheckNoSymlinks` (workspace) ; `TestSymlinkFiles`,
    `TestSensitiveFiles_IncludesSymlinks`, `TestOrderForReview_SymlinkFirst`,
    `TestReviewDiff_SymlinkIsUnseenWhenClipped`, `TestTicket_IsSensitive`,
    `TestManager_SymlinkIsSentBackThenFails` (tickets) ;
    `TestDeploy_RefusesSymlink` (deploy) ;
    `TestTicketSensitiveFiles_Symlink` (templates).
- **Ticket « Sécu sandbox-claude-jeton-oauth-substitue-hot — le jeton OAuth renvoyé par une session ne revient que s'il est du même compte [haute] » : fait.**
  - **Faille** : le dossier jetable (`sessionConfig.Dir`) est en écriture
    dans le bac à sable ; le code d'un ticket (`go test`, Bash de Claude)
    pouvait y écrire `.credentials.json` avec un jeton valide **d'un autre
    compte Anthropic** et une échéance lointaine. `renewToken` ne
    vérifiait que la forme, l'échéance et l'hôte inchangé : le jeton était
    recopié, et toutes les sessions Claude de l'hôte (interactive, tickets,
    assistant — documents, emails, notes) passaient par ce compte ; avec
    une organisation Team/Enterprise, ses réglages gérés (hooks,
    permissions, `ANTHROPIC_BASE_URL`) s'appliquaient hors du bac à sable.
    Même faille si l'hôte avait un `.credentials.json` sans
    `claudeAiOauth` : la session pouvait en ajouter un.
  - **Correctif** (vérifier le compte, plutôt que refaire le flux de
    rafraîchissement OAuth de Claude Code, non documenté) :
    1. identité attendue lue hors du bac à sable : `oauthAccount`
       (`accountUuid`, `organizationUuid`) du fichier d'état **de l'hôte**
       (`sessionConfig.hostState`, masqué dans le bac à sable, jamais la
       copie), sinon profil OAuth interrogé avec le jeton d'origine (en
       mémoire de Jarvis) ;
    2. identité du nouveau jeton : `GET
       https://api.anthropic.com/api/oauth/profile` (`Authorization:
       Bearer`, `anthropic-beta: oauth-2025-04-20`), `account.uuid` et
       `organization.uuid` (`httpProfileFetcher` : délai 10 s, redirections
       jamais suivies, corps borné à 1 Mio, aucune erreur ne contient le
       jeton) ;
    3. refus par défaut (`errForeignToken` ou erreur) : identité
       introuvable, appel en échec, réponse non 200 ou mal formée, compte
       vide, écart de compte ou d'organisation, hôte sans `claudeAiOauth`.
       L'hôte garde son fichier, avertissement au journal. Le contrôle
       « hôte inchangé » reste le dernier, après les appels réseau ;
    4. `Finish` : délai propre de 15 s (`context.WithoutCancel`), le
       contexte de la session pouvant avoir expiré.
    L'appel de profil entre dans l'exception 5 (jeton seul, vers l'API
    d'Anthropic, comme Claude Code lui-même).
  - **Limites** : le format du profil n'est pas documenté par Anthropic ;
    s'il change, plus aucun jeton renouvelé n'est recopié (déconnexion
    possible de l'hôte, réparée par `/login`, journalisée) — REC-26.
    `credMu` est tenu pendant les appels (20 s au plus), ce qui sérialise
    les fins de session.
  - Tests : `TestRenewToken_RejectsTokenOfAnotherAccount` (faille
    reproduite, vue rouge sans la comparaison), `…_RejectsOtherOrganization`,
    `…_FailsClosed`, `…_ExpectedIdentityFromHostState`,
    `…_HostWithoutOAuthGetsNone`, `…_UnchangedSessionLeavesHostUntouched`
    (aucun appel réseau) ; `TestHTTPProfileFetcher` (`httptest` :
    en-têtes, erreurs, corps trop gros, redirection non suivie) ;
    `TestSessionConfig_CopiesCredentialsAndState` (`hostState` côté hôte) ;
    `TestCLI_SandboxedRequest_ForeignTokenNotCopied` de bout en bout.
- **Ticket « Sécu deploy-cgo-include-hors-commit — jamais de cgo, ni en vérification ni en production [haute] » : fait.**
  - **Faille** : `buildEnv` ne coupait pas cgo et laissait passer `CGO_*`,
    `CC` et `CXX` ; sous Linux avec gcc, `GoBuild` (hors bac à sable,
    droits de Jarvis) compilait les préambules cgo. Un ticket pouvait
    écrire un en-tête ignoré dans sa copie (`.cache/x.h`, constructeur C
    qui lit `MONGO_URI`), puis versionner un `.go` ordinaire avec
    `#if __has_include("/home/…/.jarvis/worktrees/<t>/.cache/x.h")` /
    `#include` et `import "C"` (ou `#cgo CFLAGS: -I/abs`, `#cgo LDFLAGS:
    -L/abs -lx`). Dans le bac à sable, `~/.jarvis` masqué : l'en-tête
    introuvable, vérification verte ; en production, inclus et exécuté au
    redémarrage. Aucune règle ne marquait ce fichier sensible. Même classe
    que le lien symbolique.
  - **Correctif** (le projet n'utilise pas cgo ; dépendances en Go pur) :
    1. environnement : `CGO_ENABLED=0` dans `buildEnvPinned` et dans
       l'environnement du `Checker` (vérification et production compilent
       la même chose) ; `buildEnv` ne transmet plus `CGO_*`, `CC`, `CXX` ;
    2. `GoBuild` appelle `checkNoCgo` avant `go build` : parcours de
       l'arbre exporté (seuls les dossiers `.x`, non importables, sont
       sautés : `testdata`, `vendor` et `_x` ne sont ignorés que par
       `./...`, un import explicite les compile, et la Go assembly `.s`
       accepte `#include "/abs"` même avec `CGO_ENABLED=0`), refus d'un
       `.go` qui importe `"C"` (`go/parser`,
       `ImportsOnly`) et de tout source non Go compilé ou lié (`.c`, `.h`,
       `.s`, `.S`, `.syso`, `.cpp`, `.m`, `.f`, `.swig`…) ; insensible à un
       `.gitattributes` qui masquerait le diff ;
    3. fin du développement et `Deploy` : `tickets.CgoFiles(diff)` (lignes
       ajoutées `import "C"`, directive `#cgo`, source non Go) — diff
       renvoyé à l'agent puis échec, refus dans `Deploy` même validé
       (`tickets.ErrCgoRefused`).
  - **Limites** : une dépendance qui exigerait cgo ne compilerait plus
    (voulu ; toute dépendance passe déjà par SEC-04). `CgoFiles` peut
    renvoyer à tort un `"C"` seul sur sa ligne hors import (renvoi à
    l'agent seulement). `internal/testrunner` (onglet Tests, sur main)
    garde le `CGO_ENABLED` de l'hôte.
  - Tests : `TestGoBuild_RefusesCgoPackage`,
    `TestBuildEnv_CgoPreambleOutsideTreeNeverCompiled` (en-tête `#error`
    hors de l'arbre : la faille elle-même),
    `TestGoBuild_RefusesAssemblyInUnderscoreDirImportedExplicitly`,
    `TestBuildEnv_DisablesCgoAndDropsCompilerSettings`,
    `TestBuildEnv_GoSeesCgoDisabled`, `TestCheckNoCgo`,
    `TestDeploy_RefusesCgo` (deploy) ; `TestCgoFiles`,
    `TestIsNonGoSourcePath`, `TestManager_CgoIsSentBackThenFails`
    (tickets) ; `TestChecker_TestsRunWithCgoDisabled` (workspace).
- **Ticket « Sécu relecture-templ-fraicheur-dossier-ignore — un _templ.go n'est « généré » que si templ l'a recréé [haute] » : fait.**
  - **Faille** : `FreshTempl` tenait pour frais tout candidat dont le
    contenu après `templ generate ./...` égalait celui d'avant. Or templ
    saute, comme l'outil go, les dossiers `.x`, `_x`, `vendor`,
    `node_modules` (et `testdata`) : un `internal/_x/x_templ.go` à
    `func init()` malveillant, à côté d'un `x.templ` anodin versionné, n'était
    jamais réécrit, donc « prouvé » généré, retiré du diff relu et présenté
    comme « vérifié identique » ; un `import _ ".../internal/_x"` le faisait
    compiler en production. Même effet pour tout fichier que la génération
    ne touche pas (mode paresseux, échec partiel à code 0).
  - **Correctif** :
    1. preuve positive : après la photo et avant la génération, chaque
       candidat est supprimé de la copie ; seul est frais un candidat
       recréé par la génération, fichier ordinaire identique octet pour
       octet à l'original ;
    2. remise en état garantie : `restoreTempl` puis `restoreCandidates`
       (indépendante de la photo) remettent contenu et droits (`Chmod`) de
       chaque candidat, y compris si la suppression ou la génération échoue,
       ou si un lien a pris sa place ;
    3. défense en profondeur : `tickets.IsTemplGeneratedPath` et
       `workspace.templCandidate` refusent tout chemin dont un élément
       commence par « . » ou « _ », ou vaut `vendor`, `node_modules` ou
       `testdata` (`templSkippedByTool` / `templSkippedPath`, même règle).
  - **Limites** : un `_templ.go` légitime sous `_x/`, `testdata/` ou
    `vendor/` reste relu (voulu). Si templ ne régénère qu'une partie des
    fichiers, les autres restent relus (refus par défaut).
  - Tests : `TestChecker_FreshTempl_UntouchedCandidateNotFresh` (la faille
    elle-même), `TestChecker_FreshTempl_SkippedDirectoryNotFresh`,
    `TestChecker_FreshTempl_CandidateRemovedDuringGenerate`,
    `TestChecker_FreshTempl_RestoresCandidatesOnFailure`,
    `TestTemplCandidate_RefusesSkippedDirectories` (workspace) ;
    `TestIsTemplGeneratedPath`, `TestManager_GeneratedFiles` (tickets).
- **Ticket « Sécu relecture-visuelle-env-hote-code-non-rel — les instances de contrôle n'ont ni secret, ni vraie base, ni réseau [haute] » : fait.**
  - **Faille** : la relecture visuelle (tickets du modèle local, gabarit
    `.templ` touché) compilait et lançait la version du ticket avec tout
    `os.Environ()` du processus en service (`MONGO_URI` d'Atlas avec son
    mot de passe, `MONGO_LOCAL_URI`…) et le réseau partagé, même quand la
    relecture du code avait refusé le diff. Les collections `*_visualcheck`
    ne cloisonnaient rien : le code du ticket pouvait lire `MONGO_URI`,
    vider toutes les collections de tous les environnements et les envoyer
    dehors. L'essai à blanc avait le même défaut (limite assumée de SEC-17).
    Même sans l'URI, le mongod local de référence (sans authentification,
    `127.0.0.1:27017`) restait joignable.
  - **Correctif** :
    1. `MultiReviewer` s'arrête au premier refus ou échec : la relecture
       visuelle ne tourne qu'après une relecture du code favorable (verdict :
       refus si la relecture du code échoue, cf. ticket « Sécu
       relecture-multireviewer-echec-vaut-accep » ; « Relectures suivantes
       non lancées » dans le résumé après un refus) ;
    2. environnement en liste blanche (`checkEnv` : `safecmd.Env` + variables
       Go, `GOCACHE` dédié), aucun `MONGO_*` ni secret ;
    3. site de contrôle par instance (`checksite.go`) : un `mongod` jetable
       lancé par Jarvis (`--check-mongod`, défaut `mongod` du PATH ; données
       dans un dossier temporaire hors de portée de l'instance), joint par un
       socket Unix ; options `--mongo-uri=<base jetable>`,
       `--mongo-local-uri=` (Atlas seul = la base jetable), toute vraie URI
       passée en option écrasée ;
    4. sans réseau : `deploy.IsolatedPolicy` passe à `sandbox.None`
       (`--unshare-net`). L'instance écoute sur `--listen-socket` (nouvelle
       option, socket 0600 dans le dossier 0700 du site, seul dossier
       inscriptible avec le cache Go ; une connexion par ce socket compte
       comme le bouclage pour le filtre Tailscale). Un relais HTTP de l'hôte
       sur un port libre de `127.0.0.1` y mène (Chrome, sondes) ; `--addr`
       annonce ce port (en-tête Host accepté). Instance pas encore prête : le
       relais coupe la connexion (l'essai réessaie) au lieu d'un 502.
  - **Limites** : sans bac à sable (`--sandbox=off`, ou auto sans bwrap), les
    points 1 à 3 s'appliquent mais le réseau reste partagé : du code accepté
    par la relecture peut encore joindre le mongod local sans
    authentification (journalisé : « relecture visuelle sans bac à sable »).
    Installer bubblewrap ferme ce reste. Un mongod par instance (≈ 1 à 3 s,
    cache WiredTiger 0,25 Go).
  - **Transition** : la version « avant » de la relecture visuelle est le
    binaire en service ; tant que ce ticket n'est pas déployé, il ne connaît
    pas `--listen-socket` et la relecture visuelle est notée « Relecture
    impossible » (sans peser sur le verdict). L'essai à blanc de ce ticket-ci
    est fait par l'ancien code ; les suivants par le nouveau.
  - Tests : `TestMultiReviewer_StopsAtFirstRefusal`,
    `TestMultiReviewer_StopsAfterFailure` (tickets) ; `TestIsolatedPolicy`,
    `TestSmoke_RunsInsideSandbox` (deploy) ; `TestCheckEnv_NoSecrets` (la
    faille elle-même), `TestIsolatedCommand_EnvWithoutMongo`,
    `TestNewSmoke_NoMongoEnvAndNoNetwork`,
    `TestIsolatedCommand_NoNetworkAndSiteWritable`,
    `TestCheckIsolation_ScratchDatabaseOnly`, `TestListenHTTP_*`,
    `TestStartScratchMongo_*` (`_Real` avec un vrai mongod),
    `TestServeSocketProxy*`, `TestStartCheckSite*`,
    `TestSmokeTest_Integration` (binaire compilé, vrai mongod, pages en 200 ;
    ignoré en `-short` ou sans mongod) (cmd/jarvisapp).
- **Ticket « Sécu relecture-multireviewer-echec-vaut-accep — une relecture du code en échec ne vaut jamais acceptation [haute] » : fait (02/01/2027).**
  - **Faille** : avec l'agent local, le relecteur est un `MultiReviewer`
    (code, puis visuelle). Quand la relecture du code renvoyait une erreur
    (boucle de l'agent, nombre d'étapes atteint, délai de llama.cpp, verdict
    illisible, accessError), `MultiReviewer` notait « Relecture impossible »
    dans le résumé mais gardait `Approved=true` (valeur de départ) et
    renvoyait une erreur nil. `Manager.review` ne prenait pas son chemin
    « Relecture impossible » (non accepté, revue humaine) ; `cannotDeploy`
    laissait passer, `Incomplete()` était faux, et en pilote automatique le
    diff était déployé puis poussé sans qu'aucun relecteur l'ait validé. Il
    suffisait qu'un diff (ou un texte injecté) fasse échouer le relecteur,
    sans avoir à le convaincre.
  - **Correctif** : dans `MultiReviewer`, l'échec du premier relecteur (le
    code, toujours en tête dans `wire_tickets`) remonte en erreur, comme la
    limite d'usage. `Manager.review` donne alors « Relecture impossible »
    (`Approved=false`) : revue humaine hors pilote automatique ; en pilote
    automatique, échec « Non déployé : la relecture n'a pas accepté le
    travail » (relancé si `--ticket-auto-retry`). La relecture visuelle ne
    tourne pas (le binaire du ticket n'est pas lancé). Un `MultiReviewer`
    vide n'accepte rien (erreur `tickets: aucun relecteur configuré`).
  - **Limites** : une relecture visuelle impossible (Chrome absent, binaire
    en service sans `--listen-socket`…) reste sans poids : elle est
    complémentaire et ne tourne qu'après l'acceptation du code ; l'essai à
    blanc du déploiement reste un garde-fou. La règle « premier relecteur
    obligatoire » repose sur l'ordre fixé par `wire_tickets` (rappelé dans
    le commentaire du type). Plus d'échecs en pilote automatique quand le
    modèle local est instable : c'est voulu.
  - Tests : `TestMultiReviewer_StopsAfterFailure` (code seul et code puis
    visuelle), `TestMultiReviewer_EmptyNeverApproves`,
    `TestManager_FailedCodeReviewNeverAutoDeploys` (la faille elle-même),
    `TestManager_FailedCodeReviewGoesToHumanReview` (tickets).
- **Ticket « Understand everything » — onglet Carte de l'Admin : fait
  (02/01/2027).**
  - **Besoin** : comprendre Jarvis d'un coup d'œil (données, fonctionnalités,
    écrans, interfaces), à la manière du projet GitHub « Understand-Anything ».
  - **Pourquoi pas le module lui-même** : c'est une extension de Claude Code
    qui fait lire le code par des agents et sert un tableau de bord
    React/Node. Trois règles l'excluent : dépendance nouvelle et réglages
    `.claude/` soumis à validation humaine (SEC-04), tout JavaScript dans
    `static/app.js` sous CSP `script-src 'self'`, et faire résumer le code
    par Claude hors du cycle des tickets serait un nouveau flux sortant, non
    décidé. On reprend l'idée (un graphe navigable), construite par Jarvis.
  - **`internal/appmap`** : analyse statique en bibliothèque standard
    (`go/parser`, `go/ast`, `go/doc`) — rien n'est compilé ni exécuté, aucun
    modèle. Paquets (résumé du commentaire de paquet, fichiers, lignes hors
    `_templ.go`, tests, interfaces exportées, imports dans les deux sens),
    routes `r.Get("/…", h)` de `cmd/jarvisapp` (groupe = fonction qui les
    déclare, paquets importés par le fichier du handler, gabarits exclus),
    collections (`*-collection` et préfixes `*-prefix` de `flags.go`), rôles
    et domaines (sections « Paquets » et « Binaires ») et flux sortants lus
    dans `docs/architecture-et-fonctionnalites.md`. Une source illisible ou
    une section renommée devient un avertissement affiché, jamais un
    silence ; seul un dossier sans `go.mod` est une erreur.
  - **Écran** `/admin/map` (propriétaire) : synthèse chiffrée, écrans et
    routes, paquets par domaine, fiche d'un paquet (`?focus=`, paquet
    inconnu : 404 sans écho), données (fragment `/admin/map/data` : nombre
    de documents et taille par collection, par les mêmes mesures que la
    Supervision, jointes aux options ; types de documents du registre et
    leurs champs), options d'activation, flux sortants. Simples liens, pas
    de JavaScript, pas de `templ.Raw`.
  - **Option `features.AppMap` (« carte »)**, éteinte par défaut : ni lien,
    ni route, rien n'est lu. Aucun flag ajouté (`flags.golden` inchangé).
  - **Cache** : carte construite à la première visite et gardée tant que
    `projectinfo.Fingerprint` ne change pas ; un échec n'est jamais gardé ;
    sans dépôt git, reconstruite à chaque visite avec un avertissement.
  - **Rien ne sort de la machine** : ni le code, ni les données ; les
    chiffres des collections sont des comptes, aucun document n'est lu.
  - **Reste** : des explications rédigées en langage naturel (ce que fait
    Understand-Anything avec un LLM) demanderaient d'envoyer le code à
    Claude en dehors des tickets — nouveau flux sortant, à décider
    explicitement par l'utilisateur, ticket à part. Recette : REC-28.
  - Tests : `internal/appmap` (mini-dépôt écrit dans un dossier jetable ;
    `TestBuild_RealRepository`, garde anti-dérive sur le vrai dépôt) ;
    `TestAppMap_*`, `TestBuildAppMapData`, `TestDocTypeViews`, cas
    `/admin/map` de `TestAdminPages_ContentInsideContainer` (cmd/jarvisapp).
- **Ticket « Drag and drop folder » — glisser-déposer dans Documents : fait
  (02/01/2027).**
  - **Besoin** : « drag and drop les folders comme dans Windows ». Retenu :
    ranger à la souris dans la bibliothèque, comme l'Explorateur — un
    dossier (arbre, tuile de sous-dossier) ou un document (carte) se lâche
    sur un dossier de l'arbre, « 🏠 Racine », une tuile ou un maillon du fil
    d'Ariane. Plusieurs documents cochés partent ensemble ; une carte non
    cochée part seule (la sélection est alors remplacée par elle).
  - **Aucune règle nouvelle côté serveur** : `POST /folders/{id}/move`
    (`MoveFolder`) et `POST /documents/move` (`MoveDocuments`, par le
    formulaire `#move-form`), immédiats et journalisés comme les menus. Les
    refus (dossier sous lui-même ou un descendant, nom déjà pris) s'affichent
    dans `#folder-message` ; le script écarte seulement les refus évidents
    (sur soi-même, sur son parent actuel, sur un descendant visible dans
    l'arbre).
  - **Rester sur la page** : un dépôt envoie `then=stay` ; le serveur répond
    alors `HX-Refresh: true` au lieu d'ouvrir le dossier déplacé
    (`afterMove`) — seulement option allumée, sinon `HX-Redirect` comme avant.
  - **Option `features.FolderDragDrop` (« glisser-deposer »)**, éteinte par
    défaut : aucun attribut `draggable`/`data-*`, aucun champ `then`, et
    `then=stay` ignoré. Le JavaScript (`static/app.js`, délégation sur
    `document`) ne fait rien hors d'un `[data-folder-dnd]`. Le CSS ajouté
    (curseur, cible en pointillés) est inerte sans ces attributs.
  - **Limites** : pas de glisser au doigt (iPhone) — les menus « ↪ Déplacer »
    et la barre de sélection restent. Un refus peut s'afficher hors écran si
    l'arbre est long.
  - **Hors périmètre** : lâcher dans Jarvis un dossier venu du bureau Windows
    pour l'**importer** (`webkitGetAsEntry`, parcours récursif, envoi
    `dirfile`/`path` existant) — ticket à part. Recette : REC-29.
  - Tests : `TestDragDrop_*` (cmd/jarvisapp : page et réponses éteinte à
    l'identique, marqueurs allumée, `HX-Refresh`, refus, journal, câblage
    d'`app.js`), `TestDnDAttrs_*` (templates, échappement compris).

**Reste à valider en conditions réelles** : voir `docs/recette.md` (points
à `jamais`) — notamment les trois tests des jobs sur Atlas, corrigés par
Audit 13 mais à repasser (REC-01).

## Atelier de code (cmd/codebrowser) — travail parallèle, outil de développement

**Fusionné dans `cmd/jarvisapp` au jalon 13** — cette section décrit les
moteurs (`internal/codemap`/`internal/testmap`/`internal/testrunner`),
inchangés par la fusion ; pour l'usage, voir "Application web unifiée"
plus haut.
Demandé explicitement par l'utilisateur en parallèle du jalon 12 : "une
page en local qui me permet de naviguer dans le code et dans les tests
en mode Smalltalk / Glamorous Toolkit" — navigateur de classes (types,
héritage, méthodes) + page de tests par catégorie, exécutables
localement. **Sa page de contrôle de la qualité de code et de
l'architecture logicielle**, distincte du pipeline d'extraction PDF
lui-même : aucun modèle VLM/LLM requis, aucune donnée du pipeline
touchée, pure analyse statique + exécution de `go test`.
- `internal/codemap` : `Analyze(dir string, patterns ...string)
  (*Model, error)` via `go/packages` + `go/types` (aucun code du module
  analysé n'est exécuté). Construit, pour chaque type déclaré de chaque
  package chargé : ses champs, ses méthodes **déclarées directement**
  (pas les méthodes promues par embedding — se retrouvent en suivant
  `Embeds`, exactement comme dans un vrai navigateur de classes),
  `Embeds`/`EmbeddedBy` (l'équivalent Go de "superclasses"/
  "sous-classes", cf. jalon 9) et `Implements`/`ImplementedBy` (calculé
  par `types.Implements` sur toutes les paires type-concret/interface du
  jeu chargé, valeur et pointeur).
- `internal/testmap` : `Discover(moduleDir string) ([]Category, error)`
  — parcourt les `*_test.go` (`go/parser`, pas de type-checking,
  suffisant pour repérer des fonctions `TestXxx(*testing.T)`), une
  catégorie par package. Marque chaque test unitaire/integration selon
  la contrainte de build de son fichier. **Piège rencontré et corrigé** :
  `ast.CommentGroup.Text()` retire silencieusement les commentaires-
  directives (`//go:build ...`) de son résultat — il faut lire
  `cg.List[i].Text` (le commentaire brut) pour les détecter, pas
  `cg.Text()`. Détecté par un test qui échouait vraiment
  (`TestDiscover_FindsKnownTestsInRealModule`), pas trouvé par relecture.
- `internal/testrunner` : `Run(ctx, Options) ([]PackageResult, error)`
  exécute `go test -json` (format sondé empiriquement avant d'écrire le
  parseur) et agrège les événements JSONL en résultats structurés par
  package puis par test (statut, durée, sortie complète en cas
  d'échec). Un échec de test n'est pas une erreur de `Run` (distingué
  via `*exec.ExitError`) — seul un échec de l'outillage lui-même
  (`go` introuvable, sortie illisible) en est une.
- Servi par `cmd/jarvisapp` (`GET /classes`, `GET /tests` — voir
  "Application web unifiée" plus haut ; anciennement un binaire séparé
  `cmd/codebrowser`, retiré au jalon 13). Le `Model` (types) et les
  `Category` (tests) sont calculés une fois au démarrage puis mis en
  cache dans `Server` (protégé par un `sync.RWMutex`) — `go/packages.Load`
  re-type-check tout le module à chaque appel, trop lent pour le refaire
  à chaque page vue. Bouton "↻ Rescanner le code" (`POST /refresh`) pour
  recalculer explicitement après une modification du code. Les derniers
  résultats de tests connus sont conservés à travers un rescan
  (rescanner le code ne relance pas les tests).
  - `GET /classes` : liste des packages/types (barre latérale) + détail
    du type sélectionné (champs, méthodes, `Embeds`/`EmbeddedBy`,
    `Implements`/`ImplementedBy`, chacun cliquable en HTMX vers
    `GET /classes/detail?pkg=...&name=...`).
  - `GET /tests` : une carte par catégorie (package), liste des tests
    avec statut (jamais lancé / pass / fail), durée, et pour un échec la
    trace complète affichée en place. Boutons "Lancer" par test, par
    catégorie, et "Tout lancer" (avec un variant "avec integration"
    ajoutant `-tags=integration`) — tous via `POST /tests/run` avec
    `pkg`/`name`/`integration` en query, HTMX remplace uniquement le
    fragment concerné (une ligne, une carte, ou toute la liste).
- **Validé manuellement, bout en bout, serveur réel lancé en local**
  (avant la fusion, sous l'ancien binaire `cmd/codebrowser` — mêmes
  moteurs, comportement inchangé) : `GET /classes/detail?...
  name=DocumentRecord` affiche correctement `RecordMeta` sous "Embed"
  (la relation d'héritage du jalon 9, visible dans le navigateur) ;
  `POST /tests/run?pkg=...` (catégorie) et `POST /tests/run?pkg=...
  &name=...` (test unique) exécutent vraiment `go test` et renvoient un
  statut `pass` correct pour des tests connus bons. Re-couvert par les
  tests automatisés du jalon 13 (`cmd/jarvisapp/server_test.go`).

