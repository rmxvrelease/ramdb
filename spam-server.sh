#!/bin/bash
# uso: fill-database
taskset -c 12-15 /tmp/ramdb-demo/bin/ramdb-spam -addr ":${1}" -keys 50000 -c 50 -get 90 -set 10 -del 0 -d 0
