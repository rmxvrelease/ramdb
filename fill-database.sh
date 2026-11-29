#!/bin/bash
#
# uso: fill-database.sh <porta>

taskset -c 12-15 /tmp/ramdb-demo/bin/ramdb-spam -addr ":${1}" -keys 50000 -c 50 -set 100 -get 0 -del 0 -d 20s
