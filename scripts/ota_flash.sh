#!/bin/sh
# Flash a board over Wi-Fi: ota_flash.sh <board-ip> <firmware.bin>
# The password is read from $OTA_PASSWORD_FILE (default: ota_password.txt next to the repo).
set -eu
[ $# -eq 2 ] || { echo "usage: $0 <board-ip> <firmware.bin>" >&2; exit 2; }
pw_file=${OTA_PASSWORD_FILE:-"$(dirname "$0")/../../ota_password.txt"}
pw=$(cat "$pw_file")
echo "before: $(curl -fsS --max-time 5 "http://$1/")"
# password goes through a config on stdin so it does not show up in the process list
printf 'user = "mr:%s"\n' "$pw" | curl -fsS --max-time 180 -K - -F "firmware=@$2" "http://$1/update"
for _ in $(seq 1 30); do
    sleep 2
    if out=$(curl -fsS --max-time 2 "http://$1/" 2>/dev/null); then echo "after:  $out"; exit 0; fi
done
echo "board did not come back" >&2
exit 1
