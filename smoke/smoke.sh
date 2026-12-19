#!/usr/bin/env bash
# End-to-end smoke tests for ripple's stores against the real binary and,
# for s3 / gcs, real buckets. See smoke/README.md.
#
#   smoke/smoke.sh setup    [local|s3|gcs|all]   create buckets (records them in smoke/.state)
#   smoke/smoke.sh test     [local|s3|gcs|all]   run the checks
#   smoke/smoke.sh shell    <local|s3|gcs>       fixture repo + store in a subshell, to poke around
#   smoke/smoke.sh teardown [local|s3|gcs|all]   delete what setup created
set -euo pipefail

SMOKE_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT=$(cd "$SMOKE_DIR/.." && pwd)
STATE="$SMOKE_DIR/.state"
BIN_DIR="$ROOT/bin"
RIPPLE="$BIN_DIR/ripple"
TMPDIR=${TMPDIR:-/tmp}
WORK_ROOT=$(mktemp -d "${TMPDIR%/}"/ripple-smoke.XXXXXX)
trap 'rm -rf "$WORK_ROOT"' EXIT

AWS_REGION=${AWS_REGION:-${AWS_DEFAULT_REGION:-$(aws configure get region 2>/dev/null || true)}}
AWS_REGION=${AWS_REGION:-us-east-1}
GCS_LOCATION=${RIPPLE_SMOKE_GCS_LOCATION:-US}
GCP_PROJECT=${RIPPLE_SMOKE_GCP_PROJECT:-}

# ---------- output + assertions ----------

pass=0 fail=0
c_red=$'\e[31m' c_grn=$'\e[32m' c_dim=$'\e[2m' c_off=$'\e[0m'
[[ -t 1 ]] || c_red='' c_grn='' c_dim='' c_off=''

log() { printf '%s==> %s%s\n' "$c_dim" "$*" "$c_off"; }
die() { printf '%serror: %s%s\n' "$c_red" "$*" "$c_off" >&2; exit 1; }
ok() { pass=$((pass + 1)); printf '  %sok%s   %s\n' "$c_grn" "$c_off" "$1"; }
bad() { fail=$((fail + 1)); printf '  %sFAIL%s %s\n' "$c_red" "$c_off" "$1"; [[ -z ${2:-} ]] || printf '%s\n' "$2" | sed 's/^/       /'; }

# check <name> <cmd...>: passes when the command succeeds.
check() { local name=$1; shift; local out; if out=$("$@" 2>&1); then ok "$name"; else bad "$name" "$out"; fi; }
contains() { [[ $1 == *"$2"* ]] || { printf 'want %q in:\n%s\n' "$2" "$1"; return 1; }; }
lacks() { [[ $1 != *"$2"* ]] || { printf 'did not want %q in:\n%s\n' "$2" "$1"; return 1; }; }
# skipped <output>: ripple printed its skip line and the command didn't run.
skipped() { contains "$1" "ripple: skip " && lacks "$1" "ran-api"; }
equals() { [[ $1 == "$2" ]] || { printf 'got %q, want %q\n' "$1" "$2"; return 1; }; }

# ---------- state (buckets setup created) ----------

state_get() { [[ -f $STATE ]] && sed -n "s/^$1=//p" "$STATE" | tail -1 || true; }
state_set() {
	local tmp; tmp=$(mktemp)
	{ [[ -f $STATE ]] && grep -v "^$1=" "$STATE" || true; [[ -z $2 ]] || echo "$1=$2"; } >"$tmp"
	mv "$tmp" "$STATE"
}

new_bucket_name() { echo "ripple-smoke-$(date +%Y%m%d%H%M%S)-$RANDOM"; }

need() { command -v "$1" >/dev/null || die "$1 not found on PATH"; }

backends() {
	case ${1:-all} in
		all) echo local s3 gcs ;;
		local | s3 | gcs) echo "$1" ;;
		*) die "unknown backend '$1' (want local, s3, gcs or all)" ;;
	esac
}

# ---------- setup / teardown ----------

# bucket_is_free <cmd...>: true only if the describe command reports 404, so
# setup never adopts (and teardown never deletes) a bucket that already exists.
bucket_is_free() {
	local err
	if err=$("$@" 2>&1 >/dev/null); then return 1; fi
	[[ $err == *404* || $err == *"Not Found"* || $err == *"not found"* ]]
}

setup_local() { log "local: nothing to create (each test uses a temp dir)"; }

setup_s3() {
	need aws
	local b; b=$(state_get s3_bucket)
	if [[ -n $b ]]; then log "s3: reusing s3://$b"; return; fi
	b=${RIPPLE_SMOKE_S3_BUCKET:-$(new_bucket_name)}
	bucket_is_free aws s3api head-bucket --bucket "$b" --region "$AWS_REGION" ||
		die "s3://$b already exists (or can't be checked); refusing to adopt it"
	log "s3: creating s3://$b in $AWS_REGION"
	if [[ $AWS_REGION == us-east-1 ]]; then
		aws s3api create-bucket --bucket "$b" --region "$AWS_REGION" >/dev/null
	else
		aws s3api create-bucket --bucket "$b" --region "$AWS_REGION" \
			--create-bucket-configuration "LocationConstraint=$AWS_REGION" >/dev/null
	fi
	state_set s3_bucket "$b" # before anything else can fail, so teardown finds it
	aws s3api put-public-access-block --bucket "$b" --region "$AWS_REGION" \
		--public-access-block-configuration BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true
}

setup_gcs() {
	need gcloud
	local b; b=$(state_get gcs_bucket)
	if [[ -n $b ]]; then log "gcs: reusing gs://$b"; return; fi
	b=${RIPPLE_SMOKE_GCS_BUCKET:-$(new_bucket_name)}
	bucket_is_free gcloud storage buckets describe "gs://$b" ${GCP_PROJECT:+--project="$GCP_PROJECT"} ||
		die "gs://$b already exists (or can't be checked); refusing to adopt it"
	log "gcs: creating gs://$b in $GCS_LOCATION"
	gcloud storage buckets create "gs://$b" --location="$GCS_LOCATION" \
		--uniform-bucket-level-access --public-access-prevention \
		${GCP_PROJECT:+--project="$GCP_PROJECT"} >/dev/null
	state_set gcs_bucket "$b"
}

teardown_local() { log "local: nothing to delete"; }

teardown_s3() {
	local b; b=$(state_get s3_bucket)
	if [[ -z $b ]]; then log "s3: no bucket recorded"; return; fi
	need aws
	# The bucket's own region, which may differ from today's AWS_REGION.
	local region; region=$(aws s3api head-bucket --bucket "$b" --query BucketRegion --output text)
	log "s3: deleting s3://$b ($region) and everything in it"
	aws s3 rb "s3://$b" --force --region "$region" >/dev/null
	state_set s3_bucket ""
}

teardown_gcs() {
	local b; b=$(state_get gcs_bucket)
	if [[ -z $b ]]; then log "gcs: no bucket recorded"; return; fi
	need gcloud
	log "gcs: deleting gs://$b and everything in it"
	gcloud storage rm -r "gs://$b" ${GCP_PROJECT:+--project="$GCP_PROJECT"} >/dev/null
	state_set gcs_bucket ""
}

# ---------- fixture ----------

build() {
	log "building $RIPPLE"
	(cd "$ROOT" && go build -o "$RIPPLE" .)
}

# store_spec <backend> <workdir>: the -store spec for a backend, with a
# per-run prefix so runs never see each other's markers.
store_spec() {
	local run_id; run_id="run-$(date +%s)-$RANDOM"
	case $1 in
		local) echo "dir:$2/markers" ;;
		s3) local b; b=$(state_get s3_bucket); [[ -n $b ]] || die "no s3 bucket: run 'smoke/smoke.sh setup s3' first"; echo "s3:$b/smoke/$run_id" ;;
		gcs) local b; b=$(state_get gcs_bucket); [[ -n $b ]] || die "no gcs bucket: run 'smoke/smoke.sh setup gcs' first"; echo "gcs:$b/smoke/$run_id" ;;
	esac
}

# make_repo <dir> <store spec>: a small git repo with lib <- api, web, and a
# global file, configured with `ripple init`.
make_repo() {
	local dir=$1 spec=$2
	mkdir -p "$dir"/{lib,api,web}
	echo 'package lib' >"$dir/lib/lib.go"
	echo 'package api' >"$dir/api/main.go"
	echo '<html>' >"$dir/web/index.html"
	echo 'echo ci' >"$dir/ci.sh"
	git -C "$dir" init -q
	"$RIPPLE" init -c "$dir/ripple.yaml" -target lib=lib -target api=api -target web=web \
		-global ci.sh -store "$spec" >/dev/null
	# init has no flag for deps; add api -> lib.
	awk '{ print } /^    paths: \[api\]$/ { print "    deps: [lib]" }' "$dir/ripple.yaml" >"$dir/ripple.yaml.tmp"
	mv "$dir/ripple.yaml.tmp" "$dir/ripple.yaml"
	git -C "$dir" add -A
	git -C "$dir" -c user.name=smoke -c user.email=smoke@example.invalid commit -qm fixture
}

# object_exists <spec> <key>: ask the cloud CLI directly, bypassing ripple.
object_exists() {
	local spec=$1 key=$2 type=${1%%:*} rest=${1#*:}
	local bucket=${rest%%/*} prefix=""
	[[ $rest == */* ]] && prefix=${rest#*/}/
	case $type in
		dir) [[ -f $rest/$key ]] ;;
		s3) aws s3api head-object --bucket "$bucket" --key "$prefix$key" >/dev/null 2>&1 ;;
		gcs) gcloud storage objects describe "gs://$bucket/$prefix$key" >/dev/null 2>&1 ;;
	esac
}

target_hash() { "$RIPPLE" hash -c "$1/ripple.yaml" | sed -n "s/.*\"$2\": \"sha256:\([0-9a-f]*\)\".*/\1/p"; }

# ---------- tests ----------

# Each check records ok / FAIL and moves on: commands under test are captured
# with `|| true` / `|| code=$?` so one surprise can't abort the run. Fixture
# setup still fails fast.
test_backend() {
	local backend=$1 work spec repo clone out code
	work="$WORK_ROOT/$backend"
	mkdir -p "$work"
	spec=$(store_spec "$backend" "$work")
	repo=$work/repo clone=$work/clone
	log "$backend: store $spec"
	make_repo "$repo" "$spec"
	r() { (cd "$repo" && "$RIPPLE" "$@"); }
	changed() { r changed -step test -format json 2>/dev/null || true; }

	check "init wrote the store to the config" contains "$(cat "$repo/ripple.yaml")" "store:"

	out=$(r run api:test -- sh -c 'echo ran-api' 2>&1) || true
	check "miss runs the command" contains "$out" "ran-api"
	check "marker is in the store" object_exists "$spec" "api/test/$(target_hash "$repo" api)"

	out=$(r run api:test -- sh -c 'echo ran-api' 2>&1) || true
	check "hit skips without running" skipped "$out"
	check "changed lists unmarked targets" equals "$(changed)" '["lib","web"]'
	check "status runs" r status -step test

	git clone -q "$repo" "$clone"
	out=$(cd "$clone" && "$RIPPLE" run api:test -- sh -c 'echo ran-api' 2>&1) || true
	check "fresh clone hits the same marker" skipped "$out"

	out=$(r run api:test -force -- sh -c 'echo forced' 2>&1) || true
	check "-force runs on a hit" contains "$out" "forced"

	code=0; r run web:test -- sh -c 'exit 3' >/dev/null 2>&1 || code=$?
	check "failure keeps the exit code" equals "$code" 3
	check "failure writes no marker" equals "$(changed)" '["lib","web"]'

	echo 'package lib // edit' >"$repo/lib/lib.go"
	check "dep edit invalidates dependent" equals "$(changed)" '["api","lib","web"]'
	git -C "$repo" checkout -q -- lib/lib.go
	check "revert hits the old marker" equals "$(changed)" '["lib","web"]'

	echo 'echo ci v2' >"$repo/ci.sh"
	r run web:test -- true >/dev/null 2>&1 || true
	check "global edit invalidates everything" equals "$(changed)" '["api","lib"]'
	git -C "$repo" checkout -q -- ci.sh

	check "RIPPLE_STORE overrides config" equals \
		"$(cd "$repo" && RIPPLE_STORE="dir:$work/other" "$RIPPLE" changed -step test -format json)" '["api","lib","web"]'

	if [[ $backend != local ]]; then
		local broken="${spec%%:*}:ripple-smoke-no-such-bucket-$RANDOM/x"
		code=0; out=$(r run api:lint -store "$broken" -- sh -c 'echo ran-anyway' 2>&1) || code=$?
		check "missing bucket fails safe: runs" contains "$out" "ran-anyway"
		check "missing bucket fails safe: exit 0" equals "$code" 0
	fi
}

# ---------- commands ----------

cmd_setup() { for b in $(backends "${1:-all}"); do "setup_$b"; done; }
cmd_teardown() { for b in $(backends "${1:-all}"); do "teardown_$b"; done; }

cmd_test() {
	build
	for b in $(backends "${1:-all}"); do test_backend "$b"; done
	printf '\n%d passed, %d failed\n' "$pass" "$fail"
	[[ $fail -eq 0 ]]
}

cmd_shell() {
	local backend=${1:-}
	[[ -n $backend && $backend != all ]] || die "usage: smoke/smoke.sh shell <local|s3|gcs>"
	backends "$backend" >/dev/null
	build
	local work="$WORK_ROOT" spec
	spec=$(store_spec "$backend" "$work")
	make_repo "$work/repo" "$spec"
	cat <<EOF

Fixture repo: $work/repo   (targets lib, api -> lib, web; global ci.sh)
Store:        $spec
ripple:       $RIPPLE (on PATH)

Try:
  ripple run api:test -- echo hi      # runs, writes a marker
  ripple run api:test -- echo hi      # skip
  ripple status -step test
  echo x >> lib/lib.go && ripple status -step test
  cat ripple.yaml

Exit the shell to delete the fixture (bucket objects stay until teardown).

EOF
	(cd "$work/repo" && PATH="$BIN_DIR:$PATH" "${SHELL:-bash}" -i) || true
}

case ${1:-} in
	setup) cmd_setup "${2:-all}" ;;
	test) cmd_test "${2:-all}" ;;
	teardown) cmd_teardown "${2:-all}" ;;
	shell) cmd_shell "${2:-}" ;;
	*) sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
