#!/bin/bash
# Test de SIGTERM: $1 = binario daemon, $2 = puerto (def 8421)
BIN="$1"; PORT="${2:-8421}"
ST=/tmp/pmtest/state
rm -rf /tmp/pmtest/state /tmp/pmtest/dl; mkdir -p "$ST" /tmp/pmtest/dl
cp "$BIN" /tmp/pmtest/daemon-under-test
setsid env STATE_DIRECTORY=/tmp/pmtest/state IAVI_DOWNLOAD_DIR=/tmp/pmtest/dl \
  IAVI_REDIS_ADDR=127.0.0.1:6480 IAVI_LISTEN_ADDR=127.0.0.1:$PORT \
  /tmp/pmtest/daemon-under-test >/tmp/pmtest/daemon.log 2>&1 < /dev/null &
sleep 2
DPID=$(pgrep -f 'daemon-under-tes[t]' | head -1)
echo "daemon pid=$DPID"
[ -z "$DPID" ] && { echo "FATAL: no arranco"; cat /tmp/pmtest/daemon.log; exit 1; }
MPVPID=$(pgrep -f "input-ipc-server=/tmp/pmtest" | head -1)
echo "mpv pid=$MPVPID"
echo "health=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:$PORT/api/v1/health)"
# SSE persistente como el navegador real
setsid curl -s -N "http://127.0.0.1:$PORT/api/v1/events" >/dev/null 2>&1 < /dev/null &
sleep 1
echo "socket antes: $(ls $ST/mpv-*.sock 2>/dev/null || echo ninguno)"
T0=$(date +%s%N)
kill -TERM "$DPID"
MUERTO=0
for i in $(seq 1 60); do
  kill -0 "$DPID" 2>/dev/null || { MUERTO=1; break; }
  sleep 0.25
done
T1=$(date +%s%N)
if [ "$MUERTO" = 1 ]; then
  echo "DAEMON MUERTO en $(( (T1-T0)/1000000 )) ms"
else
  echo "DAEMON SIGUE VIVO tras 15s — SIGTERM IGNORADO"
fi
sleep 0.3
if [ -n "$MPVPID" ]; then
  kill -0 "$MPVPID" 2>/dev/null && echo "MPV SIGUE VIVO (pid $MPVPID)" || echo "MPV MUERTO"
fi
pgrep -f 'input-ipc-server=/tmp/pmtest' >/dev/null && echo "MPV huerfano presente" || true
if ls "$ST"/mpv-*.sock >/dev/null 2>&1; then echo "SOCKET QUEDA: $(ls $ST/mpv-*.sock)"; else echo "SOCKET BORRADO"; fi
echo "--- log:"; cat /tmp/pmtest/daemon.log
pkill -f 'curl -s -N' 2>/dev/null
exit 0
