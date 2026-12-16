#!/usr/bin/env sh
# Exporta as tabelas do sistema legado (ControleData, Microsoft Access) para CSV,
# usando mdbtools num contêiner descartável. O .mdb é montado somente leitura.
#
#   scripts/legacy-export.sh <arquivo.mdb> <pasta-saida>
#
# Os CSV têm dados pessoais: use uma pasta fora do Git (legacy-import/ já é ignorada).
set -eu

if [ $# -ne 2 ]; then
	echo "uso: $0 <arquivo.mdb> <pasta-saida>" >&2
	exit 2
fi
mdb=$(realpath "$1")
mkdir -p "$2"
out=$(realpath "$2")

docker run --rm \
	-v "$mdb:/data/legacy.mdb:ro" \
	-v "$out:/out" \
	debian:stable-slim sh -c '
		set -e
		apt-get update -qq >/dev/null
		apt-get install -y -qq mdbtools >/dev/null
		for t in Clientes aparelho; do
			mdb-export /data/legacy.mdb "$t" > "/out/$t.csv"
		done
		chown '"$(id -u):$(id -g)"' /out/Clientes.csv /out/aparelho.csv'

for t in Clientes aparelho; do
	if [ "$(wc -l < "$out/$t.csv")" -lt 2 ]; then
		echo "erro: $out/$t.csv ficou vazio" >&2
		exit 1
	fi
done
echo "CSV gerados em $out"
