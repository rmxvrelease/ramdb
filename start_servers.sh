#!/bin/bash

rm -rf /tmp/ramdb-demo/pure/* /tmp/ramdb-demo/lsm/* /tmp/ramdb-demo/sqlite/*
mkdir -p /tmp/ramdb-demo/bin /tmp/ramdb-demo/pure /tmp/ramdb-demo/lsm /tmp/ramdb-demo/sqlite
go build -o /tmp/ramdb-demo/bin/ ./cmd/ramdb ./cmd/ramdb-spam ./cmd/ramdb-top


cd /tmp/ramdb-demo/pure;   taskset -c 0-3  ../bin/ramdb -engine pure   -port 8001 &
cd /tmp/ramdb-demo/lsm;    taskset -c 4-7  ../bin/ramdb -engine lsm    -port 8002 &
cd /tmp/ramdb-demo/sqlite; taskset -c 8-11 ../bin/ramdb -engine sqlite -port 8003 &
