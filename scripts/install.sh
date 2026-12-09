#!/bin/sh
# install.sh -- install apex and its workflow skills for one or more harnesses (see usage below).
# POSIX sh. Windows counterpart: install.ps1. Undo with uninstall.sh.

here=$(cd "$(dirname "$0")" && pwd) || exit 1
REPO=$(dirname "$here")
APEX_CONF=$here/workflows.conf
. "$here/apex-install-common.sh"

usage() {
  cat <<'EOF'
Usage: scripts/install.sh [options]

  --workflow W            orchestration (default), multi-agent, or both
  --harness H             agents (default), claude, codex, gemini, t3, custom; comma list allowed
                          (t3 = T3 Code: the agents, claude, codex and gemini skill roots)
  --skills-dir DIR        skills directory for the custom harness (implies custom)
  --prefix DIR            where apex goes (default ~/.local/bin; must be on PATH)
  --config-dir DIR        Claude config root (default $CLAUDE_CONFIG_DIR or ~/.claude)
  --with-output-style[=no|yes]   install (or remove) the Apex output style
  --with-claude-mods[=no|yes]    install (or remove) the token-spend and usage-footer mods
  --with-app[=no|yes]            install (or remove) ApexCode.app (macOS Apple Silicon arm64 only)
  --app-dir DIR                  where ApexCode.app goes (default /Applications)
  --check-ponytail        require the ponytail plugin
  --custom, --interactive ask for each choice
  --yes, --non-interactive  never ask
  --check                 run the preflight checks and exit, writing nothing
  --bin FILE              install this apex binary instead of building one with go
  -h, --help              this text

Without --workflow and --harness an interactive terminal is asked; otherwise the previous
install's choices are kept, else orchestration on agents. Exit: 0 ok, 1 conflict, 2 missing
go or claude, 64 usage.
EOF
}
usage_err() { echo "error: $*" >&2; echo "run scripts/install.sh --help" >&2; exit 64; }

WORKFLOW= HARNESS= SKILLS_DIR= PREFIX= CONFIG_DIR= STYLE= MODS= APP= APP_DIR= BIN=
PONYTAIL=0 CHECK=0 MODE= # MODE: ask, yes, or empty (ask only on a terminal)
while [ $# -gt 0 ]; do
  case $1 in
    --workflow | --harness | --skills-dir | --prefix | --config-dir | --app-dir | --bin)
      [ $# -ge 2 ] || usage_err "$1 needs a value"
      case $1 in
        --workflow) WORKFLOW=$2 ;;
        --harness) HARNESS=$2 ;;
        --skills-dir) SKILLS_DIR=$2 ;;
        --prefix) PREFIX=$2 ;;
        --config-dir) CONFIG_DIR=$2 ;;
        --app-dir) APP_DIR=$2 ;;
        --bin) BIN=$2 ;;
      esac
      shift
      ;;
    --with-output-style | --with-output-style=yes) STYLE=yes ;;
    --with-output-style=no) STYLE=no ;;
    --with-claude-mods | --with-claude-mods=yes) MODS=yes ;;
    --with-claude-mods=no) MODS=no ;;
    --with-app | --with-app=yes) APP=yes ;;
    --with-app=no) APP=no ;;
    --with-output-style=* | --with-claude-mods=* | --with-app=*) usage_err "$1: use =yes or =no" ;;
    --check-ponytail) PONYTAIL=1 ;;
    --custom | --interactive) [ "$MODE" = yes ] || MODE=ask ;; # --yes wins, as in install.ps1
    --yes | --non-interactive) MODE=yes ;;
    --check) CHECK=1 ;;
    -h | --help) usage; exit 0 ;;
    *) usage_err "unknown option $1" ;;
  esac
  shift
done

apex_resolve_env
PREFIX=${PREFIX:-$HOME/.local/bin}
APP_DIR=${APP_DIR:-/Applications}
APP_DEST=$APP_DIR/ApexCode.app
HOST_OS=${APEX_UNAME_S:-$(uname -s 2>/dev/null)}
HOST_ARCH=${APEX_UNAME_M:-$(uname -m 2>/dev/null)}
[ -z "$WORKFLOW" ] || valid_workflow "$WORKFLOW" || usage_err "unknown workflow '$WORKFLOW' (orchestration, multi-agent, both)"
[ -n "$(conf_skills orchestration)" ] && [ -n "$(conf_skills multi-agent)" ] || die 1 "$APEX_CONF does not list both workflows"
# A skills directory without an explicit harness means custom; beside one, it adds custom.
if [ -n "$SKILLS_DIR" ]; then
  case ",$HARNESS," in *,custom,*) ;; *) HARNESS=${HARNESS:+$HARNESS,}custom ;; esac
fi
[ -z "$HARNESS" ] || check_harness_list

# ---- decide what to install: flag, then prompt, then previous install, then default ----

ask() { printf '%s' "$1"; IFS= read -r REPLY || REPLY=; }
yes_no() { ask "$1 [y/N] "; case $REPLY in y | Y | yes | YES | Yes) return 0 ;; esac; return 1; }

pick_workflow() {
  def=1; case $PREV_WF in multi-agent) def=2 ;; both) def=3 ;; esac
  echo "Workflow:"
  echo "  1) $(workflow_name orchestration)"
  echo "  2) $(workflow_name multi-agent)"
  echo "  3) Both"
  ask "Choose [$def]: "
  case ${REPLY:-$def} in
    1 | orchestration) WORKFLOW=orchestration ;;
    2 | multi-agent) WORKFLOW=multi-agent ;;
    3 | both) WORKFLOW=both ;;
    *) die 64 "invalid workflow choice '$REPLY'" ;;
  esac
}

pick_harness() {
  def=${PREV_H:-agents}
  echo "Harness (comma separated for several):"
  echo "  1) agents   ~/.agents/skills"
  echo "  2) claude   $CONFIG_DIR/skills"
  echo "  3) codex    ${CODEX_HOME:-$HOME/.codex}/skills"
  echo "  4) custom   a directory you name"
  echo "  5) gemini   ${GEMINI_CONFIG_DIR:-$HOME/.gemini/config}/skills"
  echo "  6) t3       T3 Code (agents, claude, codex, gemini)"
  ask "Choose [$def]: "
  HARNESS=
  for tok in $(echo "${REPLY:-$def}" | tr ',' ' '); do
    case $tok in 1) tok=agents ;; 2) tok=claude ;; 3) tok=codex ;; 4) tok=custom ;; 5) tok=gemini ;; 6) tok=t3 ;; esac
    valid_harness "$tok" || die 64 "invalid harness choice '$tok'"
    HARNESS=${HARNESS:+$HARNESS,}$tok
  done
  case ",$HARNESS," in
    *,custom,*) if [ -z "$SKILLS_DIR" ]; then ask "Skills directory: "; SKILLS_DIR=$REPLY; fi ;;
  esac
  check_harness_list
}

PREV_WF=$(prev_workflow)
PREV_H=$(prev_harness)
PROMPT=0
if [ "$MODE" = ask ]; then PROMPT=1
elif [ "$MODE" != yes ] && { [ -z "$WORKFLOW" ] || [ -z "$HARNESS" ]; } && [ -t 0 ]; then PROMPT=1; fi

KEPT=0
if [ -z "$WORKFLOW" ]; then
  if [ "$PROMPT" = 1 ]; then pick_workflow
  elif [ -n "$PREV_WF" ]; then WORKFLOW=$PREV_WF; KEPT=1
  else WORKFLOW=orchestration; fi
fi
if [ -z "$HARNESS" ]; then
  if [ "$PROMPT" = 1 ]; then pick_harness
  elif [ -n "$PREV_H" ]; then
    HARNESS=$PREV_H; KEPT=1
    # A custom directory is not derivable from the name; take it from the previous install.
    if [ -z "$SKILLS_DIR" ]; then SKILLS_DIR=$(mf_rows | awk -F'\t' '$1 == "custom" { print $2; exit }'); fi
    check_harness_list
  else HARNESS=agents; fi
fi
[ "$KEPT" = 0 ] || echo "keeping workflow $WORKFLOW, harness $HARNESS from previous install; pass --workflow/--harness to change"

if [ "$PROMPT" = 1 ]; then
  case ",$HARNESS," in
    *,claude,* | *,t3,*)
      [ -n "$STYLE" ] || { yes_no "Install the Apex output style?" && STYLE=yes; }
      [ -n "$MODS" ] || { yes_no "Install the Claude mods (token-spend, usage-footer)?" && MODS=yes; }
      [ "$PONYTAIL" = 1 ] || { yes_no "Require the ponytail plugin?" && PONYTAIL=1; }
      ;;
  esac
fi

TARGETS=$(targets)
SKILLS=$(workflow_skills "$WORKFLOW")
STYLE_FILE=$(style_file)
BIN_DEST=$PREFIX/apex$EXE

if [ "$PROMPT" = 1 ]; then
  echo "Will install:"
  echo "  workflow: $(workflow_name "$WORKFLOW") ($WORKFLOW)"
  echo "  skills:   $(echo $SKILLS)"
  while IFS=$TAB read -r h d; do echo "  harness:  $h -> $d"; done <<EOF
$TARGETS
EOF
  echo "  apex:     $BIN_DEST"
  [ -z "$STYLE" ] || echo "  output style: $STYLE"
  [ -z "$MODS" ] || echo "  claude mods:  $MODS"
  [ -z "$APP" ] || echo "  apexcode app: $APP ($APP_DEST)"
  ask "Proceed? [Y/n] "
  case $REPLY in n | N | no | NO | No) echo "aborted; nothing written"; exit 1 ;; esac
fi

# ---- preflight: every check, zero writes ----

if [ -z "$BIN" ] && ! command -v go >/dev/null 2>&1; then die 2 "go is not on PATH, so apex cannot be built; install Go or pass --bin FILE"; fi
if [ "$MODS" = yes ] && ! command -v claude >/dev/null 2>&1; then die 2 "claude is not on PATH; --with-claude-mods needs the claude CLI"; fi
[ -z "$BIN" ] || [ -f "$BIN" ] || usage_err "--bin $BIN is not a file"
if [ "$PONYTAIL" = 1 ] && ! plugin_installed ponytail@ponytail; then
  die 1 "ponytail plugin is not installed: /plugin marketplace add DietrichGebert/ponytail, then /plugin install ponytail@ponytail"
fi
for l in "$CONFIG_DIR/bin/apex" "$CONFIG_DIR/bin/apex.exe"; do
  [ -e "$l" ] && die 1 "$l is a legacy Apex v0.3 install and shadows the new apex on PATH; remove it first: example/scripts/uninstall.sh"
done
for s in $SKILLS; do
  [ -f "$REPO/skills/$s/SKILL.md" ] || die 1 "skills/$s/SKILL.md is missing from $REPO"
done
while IFS=$TAB read -r h d; do
  for s in $SKILLS; do
    if [ -e "$d/$s" ] && [ ! -f "$d/$s/$APEX_MARK" ]; then die 1 "$d/$s exists and was not installed by apex; move it first"; fi
  done
done <<EOF
$TARGETS
EOF
if [ "$STYLE" = yes ]; then
  [ -f "$REPO/output-styles/apex.md" ] || die 1 "output-styles/apex.md is missing from $REPO"
  if [ -e "$STYLE_FILE" ] && ! style_marked "$STYLE_FILE"; then die 1 "$STYLE_FILE exists and was not installed by apex; move it first"; fi
fi
if [ "$MODS" = yes ]; then
  for m in $APEX_MODS; do
    if foreign_mod "$m"; then die 1 "another $m plugin is installed; uninstall it first: claude plugin uninstall <$m@marketplace>"; fi
  done
fi
if [ "$APP" = yes ]; then
  if [ "$HOST_OS" != Darwin ]; then
    die 1 "--with-app is supported on macOS Apple Silicon (M-series, arm64) only; use make app-package-linux or app-package-windows on $HOST_OS"
  fi
  if [ "$HOST_ARCH" != arm64 ]; then
    die 1 "ApexCode on macOS requires Apple Silicon (M-series, arm64); Intel ($HOST_ARCH) is not supported"
  fi
  command -v go >/dev/null 2>&1 || die 2 "go is not on PATH; --with-app needs Go to build ApexCode"
  command -v npm >/dev/null 2>&1 || die 2 "npm is not on PATH; --with-app needs Node.js/npm to build ApexCode"
  command -v codesign >/dev/null 2>&1 || die 2 "codesign is not on PATH; install Xcode Command Line Tools"
  [ -f "$REPO/app/go.mod" ] || die 1 "app/go.mod is missing from $REPO"
  if [ -e "$APP_DEST" ] && ! app_marked "$APP_DEST"; then
    die 1 "$APP_DEST exists and was not installed by apex; move it first"
  fi
fi
if [ "$CHECK" = 1 ]; then echo "[ok] preflight passed; nothing written"; exit 0; fi

# ---- install ----

mkdir -p "$PREFIX" || die 1 "cannot create $PREFIX"
if [ -n "$BIN" ]; then SRC=$BIN
else
  (cd "$REPO" && GOWORK=off go build -trimpath -o "bin/apex$EXE" ./cmd/apex) || die 1 "go build failed"
  SRC=$REPO/bin/apex$EXE
fi
# copy then rename: overwriting a binary in place on macOS keeps a stale code signature and the kernel kills it (137)
cp "$SRC" "$BIN_DEST.tmp" && mv -f "$BIN_DEST.tmp" "$BIN_DEST" || die 1 "cannot copy apex to $BIN_DEST"
chmod +x "$BIN_DEST" 2>/dev/null
OLD_BIN=$(mf_get bin)
if [ -n "$OLD_BIN" ] && [ "$OLD_BIN" != "$BIN_DEST" ] && [ -f "$OLD_BIN" ]; then rm -f "$OLD_BIN"; fi

# Sweep where the previous install put skills as well as where this one does, so switching
# workflow or harness leaves nothing stale. Unmarked skills are never touched.
while IFS=$TAB read -r h d; do remove_marked "$d"; done <<EOF
$(prev_rows)
$TARGETS
EOF
while IFS=$TAB read -r h d; do
  mkdir -p "$d" || die 1 "cannot create $d"
  for s in $SKILLS; do
    cp -R "$REPO/skills/$s" "$d/$s" || die 1 "cannot copy skill $s to $d"
    : >"$d/$s/$APEX_MARK" || die 1 "cannot mark $d/$s"
  done
done <<EOF
$TARGETS
EOF

# Claude extras: touched only when asked for.
if [ "$STYLE" = yes ]; then
  mkdir -p "$(dirname "$STYLE_FILE")" && cp "$REPO/output-styles/apex.md" "$STYLE_FILE" || die 1 "cannot install $STYLE_FILE"
elif [ "$STYLE" = no ]; then remove_style; fi
if [ "$MODS" = yes ]; then
  claude plugin marketplace add "$REPO/mods" || die 1 "claude plugin marketplace add failed"
  for m in $APEX_MODS; do claude plugin install "$m@apex" || die 1 "claude plugin install $m@apex failed"; done
elif [ "$MODS" = no ]; then remove_mods; fi

# ApexCode desktop app (macOS Apple Silicon arm64 only): touched only when asked for.
INSTALLED_APP=$(mf_get app)
if [ "$APP" = yes ]; then
  mkdir -p "$APP_DIR" || die 1 "cannot create $APP_DIR"
  (cd "$REPO/app/frontend" && if [ -f package-lock.json ]; then npm ci; else npm install; fi && npm run build) || die 1 "ApexCode frontend build failed"
  (cd "$REPO/app" && mkdir -p bin && \
    CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS=-mmacosx-version-min=13.0 CGO_LDFLAGS=-mmacosx-version-min=13.0 \
    go build -tags production -trimpath -ldflags="-w -s" -o bin/apexcode .) || die 1 "ApexCode Go build failed"
  APP_STAGE=$(mktemp -d "${TMPDIR:-/tmp}/apexcode-app.XXXXXX") || die 1 "cannot create staging dir"
  mkdir -p "$APP_STAGE/ApexCode.app/Contents/MacOS" "$APP_STAGE/ApexCode.app/Contents/Resources" || { rm -rf "$APP_STAGE"; die 1 "cannot stage ApexCode.app"; }
  cp "$REPO/app/bin/apexcode" "$APP_STAGE/ApexCode.app/Contents/MacOS/apexcode" && \
    cp "$REPO/app/build/darwin/Info.plist" "$APP_STAGE/ApexCode.app/Contents/Info.plist" && \
    cp "$REPO/app/build/darwin/icons.icns" "$APP_STAGE/ApexCode.app/Contents/Resources/icons.icns" || { rm -rf "$APP_STAGE"; die 1 "cannot copy ApexCode bundle assets"; }
  if [ -f "$REPO/app/build/darwin/Assets.car" ]; then
    cp "$REPO/app/build/darwin/Assets.car" "$APP_STAGE/ApexCode.app/Contents/Resources/Assets.car" || { rm -rf "$APP_STAGE"; die 1 "cannot copy Assets.car"; }
  fi
  : >"$APP_STAGE/ApexCode.app/Contents/Resources/$APEX_MARK" || { rm -rf "$APP_STAGE"; die 1 "cannot mark ApexCode.app"; }
  xattr -cr "$APP_STAGE/ApexCode.app" && \
    codesign --force --deep --sign - "$APP_STAGE/ApexCode.app" && \
    codesign --verify --deep --strict "$APP_STAGE/ApexCode.app" || { rm -rf "$APP_STAGE"; die 1 "codesign failed for ApexCode.app"; }
  if [ -n "$INSTALLED_APP" ] && [ "$INSTALLED_APP" != "$APP_DEST" ]; then remove_app "$INSTALLED_APP"; fi
  rm -rf "$APP_DEST" && mv "$APP_STAGE/ApexCode.app" "$APP_DEST" || { rm -rf "$APP_STAGE"; die 1 "cannot install ApexCode.app to $APP_DEST"; }
  rm -rf "$APP_STAGE"
  INSTALLED_APP=$APP_DEST
elif [ "$APP" = no ]; then
  remove_app "$INSTALLED_APP" "$APP_DEST"
  INSTALLED_APP=
fi

# Manifest: written to a temp file and renamed, so it is never half written.
mkdir -p "$(dirname "$MANIFEST")" || die 1 "cannot create $(dirname "$MANIFEST")"
tmp=$MANIFEST.tmp.$$
{
  printf 'version\t1\nworkflow\t%s\nbin\t%s\nconfig\t%s\n' "$WORKFLOW" "$BIN_DEST" "$CONFIG_DIR"
  [ -z "$INSTALLED_APP" ] || printf 'app\t%s\n' "$INSTALLED_APP"
  while IFS=$TAB read -r h d; do printf 'skills\t%s\t%s\n' "$h" "$d"; done <<EOF
$TARGETS
EOF
} >"$tmp" && mv -f "$tmp" "$MANIFEST" || die 1 "cannot write $MANIFEST"

case ":$PATH:" in *":$PREFIX:"*) ;; *) warn "$PREFIX is not on PATH; every skill calls a bare apex" ;; esac
echo "[ok] apex -> $PREFIX; workflow $WORKFLOW ($(echo $SKILLS | wc -w | tr -d ' ') skills) -> $(echo "$TARGETS" | cut -f2 | tr '\n' ' '). Restart your harness."
