.PHONY: test test-integration cover-integration build build-app build-launcher package-app signing-identity templ fmt vet vuln lint run-app

test:
	go test ./...

# Nécessite pdftotext/pdftoppm (poppler-utils) sur le PATH.
test-integration:
	go test ./... -tags=integration

# Couverture avec les tests d'intégration (audit QUA-08) : à lancer sur
# la machine qui a les secrets (MONGO_URI, poppler, LibreOffice…) ; sans
# eux, les tests concernés sont sautés et la mesure vaut la couverture
# unitaire.
cover-integration:
	go test -tags=integration -coverprofile=coverage-integration.out ./...
	go tool cover -func=coverage-integration.out | tail -n 1

build:
	go build -o bin/jarvis ./cmd/jarvis

# Application web unifiée (upload/suivi de documents + navigateur de
# classes/tests) — cf. CLAUDE.md section "Application web unifiée
# (cmd/jarvisapp)". Remplace depuis le jalon 13 les anciens binaires
# séparés cmd/jarvisweb et cmd/codebrowser.
build-app: templ
	go build -o bin/jarvisapp ./cmd/jarvisapp

# Régénère cmd/jarvisapp/templates/*_templ.go à partir des .templ.
# Nécessite `go install github.com/a-h/templ/cmd/templ@latest`.
templ:
	templ generate ./...

# Lance l'application web unifiée en local. Adapter les URLs/modèles/Mongo
# à ton setup (cf. CLAUDE.md, section "Application web unifiée") —
# MONGO_URI doit être exporté dans l'environnement (jarvisapp la lit
# là : en option, son mot de passe serait visible dans ps). Les deux serveurs
# llama.cpp (VLM :8080, LLM :8081) doivent déjà tourner.
run-app: build-app
	./bin/jarvisapp \
		--vlm-url http://127.0.0.1:8080/v1 --vlm-model olmOCR-2-7B-1025 \
		--llm-url http://127.0.0.1:8081/v1 --llm-model qwen3-8b \
		--out-dir ./data/results

# Lanceur : démarre VLM + LLM + jarvisapp en un geste, ouvre le
# navigateur — cf. CLAUDE.md, jalon 14.
build-launcher:
	go build -o bin/jarvis-launcher ./cmd/jarvis-launcher

# Identité de signature locale et stable (une fois par machine) : macOS
# reconnaît alors Jarvis.app d'une compilation à l'autre et garde son
# autorisation d'accès au dossier Documents. Cf. scripts/signing_identity.sh.
signing-identity:
	./scripts/signing_identity.sh

# Empaquette jarvis-launcher en .app macOS minimal (juste la structure
# Info.plist standard, aucun outil tiers) pour un raccourci Dock.
# Signé avec l'identité locale (make signing-identity), sinon ad hoc.
# Premier lancement via clic droit > Ouvrir dans le Finder (Gatekeeper).
package-app: build-launcher
	rm -rf dist/Jarvis.app
	mkdir -p dist/Jarvis.app/Contents/MacOS
	# cp -X : sans attributs étendus — com.apple.macl (posé par macOS,
	# impossible à retirer ensuite) empêcherait la signature.
	cp -X packaging/macos/Info.plist dist/Jarvis.app/Contents/Info.plist
	cp -X bin/jarvis-launcher dist/Jarvis.app/Contents/MacOS/jarvis-launcher
	./scripts/sign_app.sh dist/Jarvis.app
	@echo "dist/Jarvis.app prêt — glisse-le dans /Applications ou le Dock."

fmt:
	gofmt -l .

vet:
	go vet ./...

# Versions des outils d'analyse, lancés par `go run` : ils n'entrent pas
# dans go.mod (audit SEC-15, QUA-07). Réseau requis (téléchargement de
# l'outil ; base de vulnérabilités vuln.go.dev pour govulncheck).
GOVULNCHECK_VERSION ?= latest
STATICCHECK_VERSION ?= latest

# Vulnérabilités connues des dépendances (audit SEC-15). À lancer
# périodiquement, et avant de valider un ticket qui modifie go.mod.
vuln:
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

# Analyse statique (audit QUA-07) : informative pour l'instant, pas dans
# la vérification des tickets tant que la base n'est pas nettoyée.
lint:
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...
