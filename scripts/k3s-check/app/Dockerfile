# The app the k3s check deploys: it answers with its variable and with what its
# volume holds, and has the bash the console's terminal opens.
FROM python:3.13-slim
CMD mkdir -p /data /www; [ -f /data/kept ] || echo kept > /data/kept; \
    echo "$GREETING $(cat /data/kept)" > /www/index.html; \
    echo "check app started"; exec python3 -m http.server 8080 -d /www
