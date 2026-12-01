# Relatório: tamanho do pool de goroutines

`report.py` gera `docs/ramdb-pool-size-report.pdf` a partir dos dados em `data/`.

## Gerar o PDF

```bash
python -m venv .venv
.venv/bin/pip install -r report/requirements.txt
.venv/bin/python report/report.py                       # lê report/data, escreve docs/ramdb-pool-size-report.pdf
.venv/bin/python report/report.py --data outro/dir --out /tmp/relatorio.pdf
```

Os números, tabelas e gráficos vêm dos dados. Parte do texto, porém, interpreta a
medição de 2026-12-01 (por exemplo, quais engines estão limitadas por CPU). Ao
gerar com dados novos, revise o texto em `report.py` antes de publicar.

## Os dados

| arquivo | conteúdo | origem |
|---|---|---|
| `results.csv` | uma linha por engine × tamanho de pool | `sweep-pool.sh` |
| `meta.env` | commit, data, configuração e máquina da medição | `sweep-pool.sh` |
| `history.csv` | vazão em pool = clientes de versões anteriores do código | medido à mão (abaixo) |
| `storm.csv` | pool = clientes vs. mais clientes que o pool | medido à mão (abaixo) |
| `cpu.csv` | %CPU do servidor e do cliente em pool = clientes | medido à mão (abaixo) |

### results.csv e meta.env

```bash
./sweep-pool.sh /tmp/sweep
cp /tmp/sweep/results.csv /tmp/sweep/meta.env report/data/
```

### storm.csv

Mostra quanto custa recusar conexões. Para cada linha, com um servidor novo:

```bash
taskset -c 0-1 ramdb -engine pure -port 9100 -workers <pool> >/dev/null &
taskset -c 2-15 ramdb-spam -addr :9100 -keys 10000 -c <clientes> -d 4s
```

`full` e `answered_per_s` vêm da linha `total` do ramdb-spam (`full` e `respondidos/s`).
Os dados atuais usam pool 32 e 8, cada um com clientes = pool e com 64 clientes.

### cpu.csv

Com o servidor em `-workers 64` e o ramdb-spam com `-c 64 -d 6s`, como acima,
`top -b -n2 -d2 -p <pid do ramdb>,<pid do ramdb-spam>` depois de 2 s de carga;
a coluna `%CPU` da segunda amostra (100% = um núcleo).

### history.csv

Vazão em pool 64 com 64 clientes, medida com o `sweep-pool.sh` (ou o equivalente
manual) em versões anteriores do código: `a0db3db`, com um cliente que abria uma
conexão TCP por request, e `55ac82d`, com o cliente keep-alive mas antes da
reescrita da engine lsm (`260968f`).
