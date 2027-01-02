#!/bin/bash
# Envoie un commit de Jarvis (main par défaut) sur la machine de test, le
# compile, redémarre et vérifie que l'application répond. Lancé depuis la
# machine de prod ; cf. docs/instance-de-test.md.
#   scripts/test_deploy.sh [commit]
set -euo pipefail
REV=$(git rev-parse --verify "${1:-main}^{commit}")
# Un redémarrage interromprait les documents en cours de lecture, peut-être
# ceux d'un essai lancé par une autre session.
if [ "${FORCE:-}" != 1 ]; then
  BUSY=$(ssh jarvis-test "mongosh --quiet jarvis_test --eval 'print(db.jobs.countDocuments({status:{\$in:[\"running\",\"pending\"]},index_only:{\$ne:true}}))'")
  if [ "$BUSY" != 0 ]; then
    echo "test occupé : $BUSY document(s) en cours. Réessaie plus tard, ou FORCE=1 pour les interrompre." >&2
    exit 3
  fi
fi
git push -q -f jarvis-test:dev/Jarvis "$REV:refs/heads/main"
ssh jarvis-test "set -e; . /etc/profile.d/jarvis-path.sh; cd ~/dev/Jarvis
[ \$(git rev-parse HEAD) = $REV ]
CGO_ENABLED=0 go build -o bin/jarvisapp.new ./cmd/jarvisapp
if [ -f bin/jarvisapp ]; then cp bin/jarvisapp bin/jarvisapp.prev; fi
mv bin/jarvisapp.new bin/jarvisapp; sudo systemctl restart jarvisapp
for i in \$(seq 40); do curl -fs -m 5 -o /dev/null http://127.0.0.1:8090/ && exit 0; sleep 1; done
echo 'la nouvelle version ne répond pas :' >&2; journalctl -u jarvisapp -n 20 --no-pager >&2; exit 1"
# Ce que la page Architecture de la prod montre de la machine de test.
ADDR=$(ssh -G jarvis-test-win | awk '/^hostname /{h=$2} /^port /{p=$2} END{print h":"p}')
NAME=$(ssh jarvis-test hostname)
umask 077
printf '{"name":"%s","addr":"%s","commit":"%s","deployed_at":"%s"}\n' "$NAME" "$ADDR" "$(git rev-parse --short "$REV")" "$(date -u +%FT%TZ)" > ~/.jarvis/test-instance.json.tmp
mv ~/.jarvis/test-instance.json.tmp ~/.jarvis/test-instance.json
echo "test à jour : $(git log -1 --format='%h %s' "$REV" | cut -c1-100)"
