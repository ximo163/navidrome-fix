#!/usr/bin/env bash
# Start the Docker image the way README.md tells people to, and upload the same song to the
# public and to a personal library. Both must end up sharing one file on disk.
# Then set up a second server from a database backup, which must know everything the first one did.
# Usage: smoke-test-image.sh <image> <platform>
set -euo pipefail
IMAGE=$1
PLATFORM=$2
SONG=tests/fixtures/test.mp3
URL=http://127.0.0.1:4533

DIR=$(mktemp -d)
mkdir "$DIR/music" "$DIR/data"
start() { # <folder>
    docker run -d --name navidrome-smoke --platform "$PLATFORM" -p 4533:4533 -v "$1:/nd" \
        -e ND_MUSICFOLDER=/nd/music -e ND_DATAFOLDER=/nd/data -e ND_BACKUP_PATH=/nd/backup \
        -e ND_DEVAUTOCREATEADMINPASSWORD=smoke-test -e ND_ENABLEINSIGHTSCOLLECTOR=false "$IMAGE" >/dev/null
}
start "$DIR"
trap 'code=$?; [ $code = 0 ] || docker logs navidrome-smoke; docker rm -f navidrome-smoke >/dev/null; exit $code' EXIT

# wait_for <command...>: retry for up to two minutes, emulated platforms are slow
wait_for() {
    for _ in $(seq 120); do
        if "$@"; then return 0; fi
        sleep 1
    done
    echo "ERROR: timed out: $*"
    return 1
}
api() { curl -fsS -H "X-ND-Authorization: Bearer $TOKEN" "$URL/api/$1" "${@:2}"; }
login() { TOKEN=$(curl -fs "$URL/auth/login" -d '{"username":"admin","password":"smoke-test"}' | jq -er .token); }
has_songs() { [ "$(api 'song?missing=false&_end=0' | jq length)" = "$1" ]; }

wait_for login
api 'upload?target=public' -F "file=@$SONG" >/dev/null
wait_for has_songs 1
api 'upload?target=personal' -F "file=@$SONG" >/dev/null
wait_for has_songs 2

files=$(docker exec navidrome-smoke find /nd -name '*.mp3' | wc -l)
inodes=$(docker exec navidrome-smoke find /nd -name '*.mp3' -exec stat -c %i {} + | sort -u | wc -l)
if [ "$files" != 2 ] || [ "$inodes" != 1 ]; then
    echo "ERROR: expected 2 names for 1 file, got $files names for $inodes files"
    exit 1
fi
echo "OK: $PLATFORM image starts, accepts uploads and stores the same song once"

song=$(api 'song?missing=false&_end=0' | jq -r '.[0].id')
api playevent -d "{\"client\":\"smoke\",\"events\":[{\"id\":\"1\",\"songId\":\"$song\",\"startedAt\":$(date +%s)000,\"playedMs\":900,\"skipped\":true}]}"
api verdict -X PUT -d "{\"songIds\":[\"$song\"],\"verdict\":\"tired\"}"
known() { api "$1" | jq -c "$2"; }
before="$(known playstats '[.plays, .skips]') $(known verdict '[.[] | [.verdict, .createdAt, .song.id]]')"

docker exec navidrome-smoke /app/navidrome backup create >/dev/null
docker rm -f navidrome-smoke >/dev/null
NEW=$(mktemp -d)
mkdir "$NEW/data"
sudo cp -r "$DIR/music" "$NEW/music"
sudo cp -r "$DIR/data/personal" "$NEW/data/personal"
sudo cp "$DIR"/backup/navidrome_backup_*.db "$NEW/data/navidrome.db"
start "$NEW"
wait_for login
wait_for has_songs 2
after="$(known playstats '[.plays, .skips]') $(known verdict '[.[] | [.verdict, .createdAt, .song.id]]')"
if [ "$before" != "$after" ]; then
    echo "ERROR: a server restored from a backup forgot something: $before -> $after"
    exit 1
fi
echo "OK: a new $PLATFORM server restored from a backup knows the plays and verdicts"
