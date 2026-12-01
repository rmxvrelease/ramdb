#!/bin/bash
#
# sweep-pool.sh: mede o efeito do tamanho do pool de goroutines (-workers do
# ramdb) no desempenho do servidor. Para cada engine e tamanho de pool, sobe um
# servidor novo num diretório vazio, preenche o banco, roda o ramdb-spam e
# junta num CSV os números vistos pelo cliente e os medidos pelo próprio
# servidor (benchmark.log).
#
# uso: ./sweep-pool.sh [diretório de saída]   (padrão: /tmp/ramdb-sweep/<data-hora>)
#
# Variáveis de ambiente (valores padrão entre parênteses):
#   ENGINES   engines testadas                  ("pure lsm sqlite")
#   POOLS     tamanhos de pool testados         ("1 2 4 8 16 32 64 128 256 512")
#   CLIENTS   workers do ramdb-spam             (64)
#   DURATION  duração de cada medição           (6s)
#   KEYS      quantidade de chaves distintas    (10000)
#   PORT      porta do servidor                 (9100)
#   SRV_CPUS  núcleos do servidor, via taskset  (0-1)
#   CLI_CPUS  núcleos do cliente, via taskset   (2 até o último)
#   KEEP_LOGS 1 mantém benchmark.log e os arquivos do banco de cada execução;
#             por padrão são apagados (uma execução pode passar de 200 MB)
set -euo pipefail

ENGINES=${ENGINES:-"pure lsm sqlite"}
POOLS=${POOLS:-"1 2 4 8 16 32 64 128 256 512"}
CLIENTS=${CLIENTS:-64}
DURATION=${DURATION:-6s}
KEYS=${KEYS:-10000}
PORT=${PORT:-9100}
SRV_CPUS=${SRV_CPUS:-0-1}
CLI_CPUS=${CLI_CPUS:-2-$(($(nproc) - 1))}
KEEP_LOGS=${KEEP_LOGS:-0}

ROOT=$(cd "$(dirname "$0")" && pwd)
OUT=$(realpath -m "${1:-/tmp/ramdb-sweep/$(date +%Y%m%d-%H%M%S)}")
BIN=$OUT/bin
CSV=$OUT/results.csv
mkdir -p "$BIN"

echo "compilando em $BIN"
(cd "$ROOT" && go build -o "$BIN/" ./cmd/ramdb ./cmd/ramdb-spam)

server_pid=""
stop_server() {
	if [ -n "$server_pid" ]; then
		kill "$server_pid" 2>/dev/null || true
		wait "$server_pid" 2>/dev/null || true
		server_pid=""
	fi
}
trap stop_server EXIT

# Espera o servidor aceitar conexões (até 5 s).
wait_for_server() {
	for _ in $(seq 50); do
		if (exec 3<>"/dev/tcp/127.0.0.1/$PORT") 2>/dev/null; then
			return 0
		fi
		kill -0 "$server_pid" 2>/dev/null || { echo "o servidor terminou ao iniciar, veja $1/server.err" >&2; exit 1; }
		sleep 0.1
	done
	echo "o servidor não respondeu na porta $PORT" >&2
	exit 1
}

# Registra com o que a medição foi feita (lido por report/report.py).
commit=$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || echo desconhecido)
git -C "$ROOT" diff --quiet HEAD 2>/dev/null || commit="$commit-dirty"
cat >"$OUT/meta.env" <<EOF
COMMIT=$commit
DATE=$(date +%Y-%m-%d)
ENGINES="$ENGINES"
POOLS="$POOLS"
CLIENTS=$CLIENTS
DURATION=$DURATION
KEYS=$KEYS
SRV_CPUS=$SRV_CPUS
CLI_CPUS=$CLI_CPUS
CPUS=$(nproc)
KERNEL="$(uname -sr)"
GO="$(go version | awk '{print $3}')"
EOF

echo "engine,pool,clients,answered_per_s,sent_per_s,ok,app_err,full,net_err,client_rt_mean_us,server_per_s,server_mean_us,server_p50_us,server_p99_us" >"$CSV"
echo "engines: $ENGINES | pools: $POOLS | clientes: $CLIENTS | duração: $DURATION | servidor em $SRV_CPUS, cliente em $CLI_CPUS"

for engine in $ENGINES; do
	for pool in $POOLS; do
		run=$OUT/$engine-$pool
		rm -rf "$run"
		mkdir -p "$run"

		# Cada execução usa um diretório novo: banco, AOF e benchmark.log começam vazios.
		# A saída padrão vai para /dev/null porque o servidor imprime cada request.
		(cd "$run" && exec taskset -c "$SRV_CPUS" "$BIN/ramdb" -engine "$engine" -port "$PORT" -workers "$pool" >/dev/null 2>server.err) &
		server_pid=$!
		wait_for_server "$run"

		# Preenche o banco antes de medir.
		taskset -c "$CLI_CPUS" "$BIN/ramdb-spam" -addr ":$PORT" -keys "$KEYS" -c 8 -set 100 -get 0 -del 0 -d 2s >/dev/null

		t0=$(date +%s%6N)
		taskset -c "$CLI_CPUS" "$BIN/ramdb-spam" -addr ":$PORT" -keys "$KEYS" -c "$CLIENTS" -d "$DURATION" >"$run/spam.txt"
		t1=$(date +%s%6N)

		# O benchmark service só grava no arquivo a cada segundo: espera o último
		# flush antes de derrubar o servidor.
		sleep 1.5
		stop_server

		# Linha final do ramdb-spam, ex:
		# total em 6s: enviados N | ok N | erro app N | full N | erro rede N | rt médio (respondidos) N µs | N respondidos/s (N enviados/s)
		read -r _sent ok app_err full net_err client_rt answered sent_per_s < <(
			grep '^total' "$run/spam.txt" | sed 's/^total em [^:]*://' | grep -o '[0-9]\+' | tr '\n' ' '
			echo
		)

		# Lado do servidor: só os requests recebidos durante a medição.
		awk -F' *[|] *' -v t0="$t0" -v t1="$t1" \
			'$1 == "REQ" && NF == 5 && $2 >= t0 && $2 <= t1 { print $4 }' "$run/benchmark.log" | sort -n >"$run/latencies.txt"
		read -r server_per_s server_mean server_p50 server_p99 < <(
			awk -v secs="$(((t1 - t0) / 1000))" '
				{ v[NR] = $1; sum += $1 }
				END {
					if (NR == 0) { print 0, 0, 0, 0; exit }
					printf "%.0f %.1f %d %d\n", NR / (secs / 1000), sum / NR, v[int(NR * 0.5) + 1], v[int(NR * 0.99) + 1]
				}' "$run/latencies.txt"
		)
		rm -f "$run/latencies.txt"
		if [ "$KEEP_LOGS" != 1 ]; then
			rm -f "$run/benchmark.log" "$run"/database.*
		fi

		echo "$engine,$pool,$CLIENTS,$answered,$sent_per_s,$ok,$app_err,$full,$net_err,$client_rt,$server_per_s,$server_mean,$server_p50,$server_p99" >>"$CSV"
		printf "%-7s pool %4s | respondidos/s %8s | full %8s | rt cliente %6s µs | servidor: média %8s µs, p99 %7s µs\n" \
			"$engine" "$pool" "$answered" "$full" "$client_rt" "$server_mean" "$server_p99"
	done
done

echo
echo "resultados em $CSV"
