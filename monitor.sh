#!/bin/bash
#
# uso: monitor_pure.sh <pure | lsm | sqlite>

cd "/tmp/ramdb-demo/${1}";   ../bin/ramdb-top -i benchmark.log; cd -;
