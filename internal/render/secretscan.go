package render

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/secretscan"
)

var scanBaseRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// secretScanStep is the build script's secret scan (source.secret_scan,
// #829), run after the source is fetched and before BuildKit: the text
// files of the tree (git grep -I: binary files left out; only those
// changed since base, a commit, when it can be fetched), files over
// secretscan.MaxFileSize skipped, the ignore list's paths left out, the
// rules of secretscan.AWK. Values stay in the task's temporary directory:
// the log gets a hash and the first 4 bytes of each (secretscan.FindingMark)
// and a summary (SummaryMark). Mode block exits on a finding not ignored;
// a scan that cannot run (each step checked: set -e does not hold in a
// function called with ||) or a file it could not open fails a blocking
// build too. Paths come NUL-separated from git (no C quoting). "" when
// off.
func secretScanStep(g *app.GitSource, base string, upload bool) string {
	mode := g.SecretScanMode()
	if mode == app.SecretScanOff {
		return ""
	}
	if !scanBaseRe.MatchString(base) || upload {
		base = ""
	}
	globs, hashes := g.SecretScanIgnore()
	ign := secretscan.IgnoreRE(globs) // no quote: ValidGlob's characters
	return fmt.Sprintf(`
fss() (
  S="$W/secret-scan"
  mkdir -p "$S/v" || exit 2
  cat > "$S/scan.awk" <<'FLOTILA_SECRET_SCAN' || exit 2
%[1]sFLOTILA_SECRET_SCAN
  cd "$W/src" || exit 2
  BASE='%[2]s' SCOPE=all CH=""
  if [ -d .git ]; then
    git -c core.quotePath=false grep -z -I -l -e '' > "$S/text.z"; [ $? -le 1 ] || exit 2
    if [ -n "$BASE" ] && [ "$BASE" != "$(git rev-parse HEAD)" ] && g fetch -q --depth 1 origin "$BASE" 2>/dev/null &&
      git -c core.quotePath=false diff -z --name-only --diff-filter=d "$BASE" HEAD > "$S/changed.z" 2>/dev/null; then
      tr '\000' '\n' < "$S/changed.z" > "$S/changed" || exit 2
      SCOPE=changed CH="$S/changed"
    fi
  else
    git -c core.quotePath=false grep --no-index -z -I -l -e '' > "$S/text.z"; [ $? -le 1 ] || exit 2
  fi
  tr '\000' '\n' < "$S/text.z" > "$S/text" || exit 2
  [ "$SCOPE" = changed ] || BASE=-
  find . -type f -size +%[3]dc > "$S/big.raw" || exit 2
  sed 's|^\./||' "$S/big.raw" > "$S/big" || exit 2
  awk -v LIST="$S/text" -v BIG="$S/big" -v CHANGED="$CH" -v OUT="$S/v" -v IGN='%[4]s' -f "$S/scan.awk" > "$S/out" || exit 2
  IGNH=' %[5]s ' I=0
  while read -r k n rule ln; do
    [ "$k" = F ] || continue
    [ -f "$S/v/$n.v" ] || continue
    h=$(sha256sum < "$S/v/$n.v" | cut -c1-16)
    case "$IGNH" in *" $h "*) I=$((I+1)); continue ;; esac
    p=$(head -c 4 "$S/v/$n.v" | base64 | tr -d '\n')
    [ -n "$p" ] || p=-
    echo "%[6]s$rule $h $ln $p $(base64 < "$S/v/$n.f" | tr -d '\n')"
  done < "$S/out"
  rm -rf "$S/v"
  set -- $(tail -n 1 "$S/out")
  [ "$1" = S ] && [ $# -eq 7 ] || exit 2
  echo "%[7]s%[8]s $SCOPE $BASE $2 $3 $4 $5 $I $6 $7"
  echo "flotila: secret scan: $2 files ($SCOPE), $(($5 - I)) findings ($I ignored), $7 unreadable"
  [ '%[8]s' = block ] || exit 0
  [ $(($5 - I)) -eq 0 ] || exit 3
  [ "$7" -eq 0 ] || exit 2
)
RC=0
fss || RC=$?
if [ "$RC" = 3 ]; then
  echo "%[9]s: remove the secrets (and rotate them), or add their hashes or paths to source.secret_scan.ignore"
  exit 1
elif [ "$RC" != 0 ]; then
  echo "%[10]s (exit $RC)"
  [ '%[8]s' != block ] || exit 1
fi`, secretscan.AWK(), base, secretscan.MaxFileSize, ign, strings.Join(hashes, " "),
		secretscan.FindingMark, secretscan.SummaryMark, mode, secretscan.BlockedLine, secretscan.FailedLine)
}
