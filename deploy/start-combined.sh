#!/bin/sh
# Starts the face service on localhost only, restarting it if it ever exits,
# then runs the backend in the foreground on the host-assigned $PORT. The
# backend's FACE_SERVICE_URL is forced to the local address here, so a
# leftover public URL in the host's environment settings can't send calls
# back out through the edge.
FACE_PORT=8001

(
  cd face-service
  while true; do
    python -m uvicorn api.main:app --host 127.0.0.1 --port "$FACE_PORT"
    echo "face service exited; restarting in 2s" >&2
    sleep 2
  done
) &

export FACE_SERVICE_URL="http://127.0.0.1:$FACE_PORT"
exec ./server
