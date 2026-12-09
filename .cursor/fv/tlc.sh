# Shared TLC runner for the TLA+ skills. A skill's check script sets the
# variables below, records its code facts with flag and assume, and then
# calls tlc_main. Source it; do not run it.
#
#   SKILL             skill directory name under .cursor/skills
#   MODULE            TLA+ module name; the model is model/$MODULE.tla
#   BOUNDS            array of CONSTANT=VALUE for the model bounds
#   PROPERTIES        array of invariants the main run checks
#   KNOWN_FINDINGS    array of PROPERTY:FIX_CONSTANT. The property must
#                     hold with FIX_CONSTANT TRUE and fail with it FALSE.
#   CONTROLS          array of PROPERTY:OVERRIDES. The property must fail
#                     with the comma-separated CONSTANT=VALUE overrides,
#                     or a pass of it proves nothing.
#   ONLY              one property to check alone, or empty
# shellcheck shell=bash

TLA_VERSION=1.8.0
TLA_SHA256=28db9aefb82351b746c3d87cfab58a9c82ae704ebcc9ee7544b79e68462d6f1b

ROOT=$(git rev-parse --show-toplevel)
SKILL_DIR="$ROOT/.cursor/skills/$SKILL"
# TLC_OUT names a subdirectory of out/, for a script that runs several
# configurations one after another.
OUT="$SKILL_DIR/out${TLC_OUT:+/$TLC_OUT}"
WORKERS=${TLC_WORKERS:-auto}
BODY='(?:(?!\n\}\n).)*?'

die() { echo "error: $*" >&2; exit 2; }

command -v java >/dev/null || die "java not found. Install a JDK 11 or newer (for example: mise exec java@temurin-21 -- $0)."
command -v perl >/dev/null || die "perl not found."

JAR=${TLA2TOOLS_JAR:-"${XDG_CACHE_HOME:-$HOME/.cache}/deedles-tray/tla2tools-$TLA_VERSION.jar"}
if [[ ! -f "$JAR" ]]; then
  mkdir -p "$(dirname "$JAR")"
  echo "downloading tla2tools.jar $TLA_VERSION to $JAR"
  curl -fsSL -o "$JAR.part" "https://github.com/tlaplus/tlaplus/releases/download/v$TLA_VERSION/tla2tools.jar"
  mv "$JAR.part" "$JAR"
fi
if [[ -z ${TLA2TOOLS_JAR:-} ]]; then
  if command -v sha256sum >/dev/null; then
    sum=$(sha256sum "$JAR" | cut -d' ' -f1)
  else
    sum=$(shasum -a 256 "$JAR" | cut -d' ' -f1)
  fi
  [[ "$sum" == "$TLA_SHA256" ]] || die "$JAR has sha256 $sum, expected $TLA_SHA256. Delete it and rerun."
fi

# anchor FILE REGEX: TRUE when REGEX (Perl, /s) matches FILE. FILE is
# relative to the repo root, or absolute.
anchor() {
  local f=$1
  [[ $f == /* ]] || f="$ROOT/$f"
  perl -0777 -ne "exit(/$2/s ? 0 : 1)" "$f" && echo TRUE || echo FALSE
}
all() { local v; for v in "$@"; do [[ $v == TRUE ]] || { echo FALSE; return; }; done; echo TRUE; }
not() { [[ $1 == TRUE ]] && echo FALSE || echo TRUE; }

# flag NAME VALUE: a code fact, passed to the model as a constant.
FLAG_NAMES=()
flag() { FLAG_NAMES+=("$1"); printf -v "FLAG_$1" %s "$2"; }

# assume DESCRIPTION VALUE: a step the model rests on. FALSE stops the
# run with MODEL STALE.
ASSUMPTIONS=()
assume() { [[ $2 == TRUE ]] || ASSUMPTIONS+=("$1"); }

# godbus_dir: the module source for the godbus version in go.mod.
godbus_dir() {
  local v
  v=$(cd "$ROOT" && go list -m -f '{{.Dir}}' github.com/godbus/dbus/v5 2>/dev/null) || die "cannot find godbus in the module cache; run go mod download"
  echo "$v"
}

_write_cfg() {
  local name=$1 overrides=$2; shift 2
  declare -A ov=()
  if [[ -n $overrides ]]; then
    local pair pairs
    IFS=',' read -ra pairs <<<"$overrides"
    for pair in "${pairs[@]}"; do
      ov[${pair%%=*}]=${pair#*=}
    done
  fi
  {
    echo "SPECIFICATION Spec"
    echo "CONSTANTS"
    local b k v
    for b in "${BOUNDS[@]}"; do
      k=${b%%=*}
      echo "  $k = ${ov[$k]:-${b#*=}}"
    done
    for k in "${FLAG_NAMES[@]}"; do
      v="FLAG_$k"
      echo "  $k = ${ov[$k]:-${!v}}"
    done
    echo "CHECK_DEADLOCK FALSE"
    echo "INVARIANT TypeOK $*"
  } >"$OUT/$name.cfg"
}

# _run NAME OVERRIDES INVARIANTS...: prints the violated invariant,
# "none", or "tool-error".
_run() {
  local name=$1 v; shift
  _write_cfg "$name" "$@"
  (cd "$OUT" && java -XX:+UseParallelGC -cp "$JAR" tlc2.TLC -config "$name.cfg" \
    -workers "$WORKERS" -metadir "$OUT/meta-$name" -nowarning "$MODULE.tla") >"$OUT/$name.out" 2>&1 || true
  if grep -q '^Model checking completed. No error has been found.' "$OUT/$name.out"; then
    echo none
  elif v=$(grep -oE '^Error: Invariant [A-Za-z]+ is violated' "$OUT/$name.out" | awk '{print $3}'); [[ -n $v ]]; then
    echo "$v"
  else
    echo tool-error
  fi
}

_states() {
  grep -oE '[0-9,]+ distinct states found' "$OUT/$1.out" | tail -1 | cut -d' ' -f1
}

tlc_main() {
  echo "code facts (model constants):"
  local k v
  for k in "${FLAG_NAMES[@]}"; do
    v="FLAG_$k"; printf '  %-36s %s\n' "$k" "${!v}"
  done
  if (( ${#ASSUMPTIONS[@]} > 0 )); then
    echo "MODEL STALE: these steps no longer match the code, so a result would not describe it:"
    printf '  %s\n' "${ASSUMPTIONS[@]}"
    exit 1
  fi

  rm -rf "$OUT" && mkdir -p "$OUT"
  cp "$SKILL_DIR/model/$MODULE.tla" "$OUT/"

  local known=("${KNOWN_FINDINGS[@]}") controls=("${CONTROLS[@]}")
  if [[ -n ${ONLY:-} ]]; then known=(); controls=(); fi
  # Break tests set FV_NO_CONTROLS: with the code already broken, the
  # controls say nothing new.
  if [[ -n ${FV_NO_CONTROLS:-} ]]; then controls=(); fi
  local is_known expected=() p e
  for p in "${PROPERTIES[@]}"; do
    is_known=0
    for e in "${known[@]}"; do [[ ${e%%:*} == "$p" ]] && is_known=1; done
    (( is_known )) || expected+=("$p")
  done
  [[ -n ${ONLY:-} ]] && expected=("$ONLY")

  local status=0 start=$SECONDS r f fix
  r=$(_run main "" "${expected[@]}")
  case $r in
    none) echo "PASS  ${expected[*]} ($(_states main) distinct states)" ;;
    tool-error) echo "TOOL ERROR, see $OUT/main.out"; status=2 ;;
    *) echo "FAIL  $r (counterexample: $OUT/main.out)"; status=1 ;;
  esac

  for e in "${known[@]}"; do
    f=${e%%:*} fix=${e#*:}
    r=$(_run "$f-with-$fix" "$fix=TRUE" "$f")
    case $r in
      none) echo "PASS  $f with $fix TRUE" ;;
      tool-error) echo "TOOL ERROR, see $OUT/$f-with-$fix.out"; status=2 ;;
      *) echo "FAIL  $r with $fix TRUE (counterexample: $OUT/$f-with-$fix.out)"; [[ $status == 0 ]] && status=1 ;;
    esac
    r=$(_run "$f" "$fix=FALSE" "$f")
    case $r in
      "$f") echo "KNOWN FINDING still present: $f with $fix FALSE (counterexample: $OUT/$f.out)" ;;
      none) echo "FIXED? $f now passes with $fix FALSE. Confirm the fix with a test, then remove it from KNOWN_FINDINGS and the findings in SKILL.md."; status=1 ;;
      tool-error) echo "TOOL ERROR, see $OUT/$f.out"; status=2 ;;
      *) echo "FAIL  $r while checking $f (counterexample: $OUT/$f.out)"; [[ $status == 0 ]] && status=1 ;;
    esac
    v="FLAG_$fix"
    if [[ ${!v} == TRUE ]]; then
      echo "FIXED? code fact $fix is TRUE, so $f now belongs in the main run. Confirm the fix with a test, then remove it from KNOWN_FINDINGS and the findings in SKILL.md."
      status=1
    fi
  done

  local name ov
  for e in "${controls[@]}"; do
    f=${e%%:*} ov=${e#*:}
    name="$f-control-${ov//[^A-Za-z0-9]/_}"
    r=$(_run "$name" "$ov" "$f")
    case $r in
      "$f") echo "PASS  $f fails with $ov, as it must" ;;
      none) echo "FAIL  $f passes with $ov, so the model no longer sees that break"; status=1 ;;
      tool-error) echo "TOOL ERROR, see $OUT/$name.out"; status=2 ;;
      *) echo "FAIL  control for $f found $r first (see $OUT/$name.out)"; [[ $status == 0 ]] && status=1 ;;
    esac
  done
  echo "model checked in $((SECONDS - start))s"

  local sync covered drift
  sync=$(sed -n 's/^Sync commit: `\([0-9a-f]*\)`.*/\1/p' "$SKILL_DIR/SKILL.md" 2>/dev/null || true)
  covered=$(sed -n 's/^- `\([^`]*\)`:.*/\1/p' "$SKILL_DIR/SKILL.md" 2>/dev/null | sort -u || true)
  if [[ -n $sync ]] && git -C "$ROOT" cat-file -e "$sync^{commit}" 2>/dev/null; then
    # shellcheck disable=SC2086
    drift=$(cd "$ROOT" && git diff --name-only "$sync" -- $covered)
    if [[ -n $drift ]]; then
      echo "covered code changed since sync commit $sync, so recheck the model against it:"
      echo "${drift//$'\n'/$'\n'  }" | sed '1s/^/  /'
    fi
  else
    echo "warning: sync commit '$sync' from SKILL.md is not in this clone; cannot check coverage drift."
  fi
  exit $status
}
