#!/usr/bin/env bash
# Install design-draft-host as a launchd agent that starts at login.
#
#   launchd/install.sh              build, write the plist, load the agent
#   launchd/install.sh --print      write the filled plist to stdout, change nothing
#   launchd/install.sh --uninstall  unload the agent and remove the plist
#
# Environment at install time:
#   DDH_ALLOW_LOGINS  comma-separated tailnet logins (default: empty, no limit)
#   DDH_DATA_DIR      data folder (default: <demo folder>/data)
set -euo pipefail
# Bash 5.2 treats "&" in a replacement text as the matched text. Turn that off.
shopt -u patsub_replacement 2>/dev/null || true

LABEL="local.design-draft-host"

demo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
template="$demo/launchd/design-draft-host.plist.template"
binary="$demo/bin/design-draft-host"
log_dir="$HOME/Library/Logs/design-draft-host"
plist="$HOME/Library/LaunchAgents/$LABEL.plist"
domain="gui/$(id -u)"

# installed_value KEY prints the value of KEY in the installed plist, if any.
installed_value() {
	plutil -extract "EnvironmentVariables.$1" raw -o - "$plist" 2>/dev/null || true
}

# A variable that is not set keeps its installed value, so a second run from a
# new shell cannot drop the allowlist or move the data folder. A variable that
# is set to an empty string clears it.
if [ "${DDH_ALLOW_LOGINS+set}" = set ]; then
	allow_logins="$DDH_ALLOW_LOGINS"
else
	allow_logins="$(installed_value DDH_ALLOW_LOGINS)"
fi
if [ -n "${DDH_DATA_DIR:-}" ]; then
	data_dir="$DDH_DATA_DIR"
else
	data_dir="$(installed_value DDH_DATA_DIR)"
	[ -n "$data_dir" ] || data_dir="$demo/data"
fi
case "$data_dir" in
/*) ;;
*)
	echo "DDH_DATA_DIR must be an absolute path: launchd runs the server in the demo folder" >&2
	exit 2
	;;
esac

xml_escape() {
	local s="$1"
	s="${s//&/&amp;}"
	s="${s//</&lt;}"
	s="${s//>/&gt;}"
	s="${s//\"/&quot;}"
	s="${s//\'/&apos;}"
	printf '%s' "$s"
}

render() {
	local out
	out="$(cat "$template")"
	out="${out//__BINARY__/$(xml_escape "$binary")}"
	out="${out//__WORKDIR__/$(xml_escape "$demo")}"
	out="${out//__DATA_DIR__/$(xml_escape "$data_dir")}"
	out="${out//__LOG_DIR__/$(xml_escape "$log_dir")}"
	# Last, so that a login cannot hold another placeholder.
	out="${out//__ALLOW_LOGINS__/$(xml_escape "$allow_logins")}"
	printf '%s\n' "$out"
}

case "${1:-}" in
--print)
	render
	;;
--uninstall)
	launchctl bootout "$domain/$LABEL" 2>/dev/null || true
	rm -f "$plist"
	echo "removed $LABEL"
	;;
"")
	mkdir -p "$demo/bin" "$log_dir" "$(dirname "$plist")"
	(cd "$demo" && go build -o "$binary" ./cmd/server)
	render >"$plist"
	plutil -lint "$plist" >/dev/null
	launchctl bootout "$domain/$LABEL" 2>/dev/null || true
	# bootout returns before launchd has removed the service. Wait for it.
	for _ in $(seq 1 20); do
		launchctl print "$domain/$LABEL" >/dev/null 2>&1 || break
		sleep 0.25
	done
	# Retry bootstrap: it can still fail with an I/O error just after bootout.
	for attempt in 1 2 3 4 5; do
		launchctl bootstrap "$domain" "$plist" && break
		[ "$attempt" -lt 5 ] || exit 1
		sleep 1
	done
	n=0
	if [ -n "$allow_logins" ]; then
		n="$(printf '%s' "$allow_logins" | tr ',' '\n' | awk 'NF { n++ } END { print n + 0 }')"
	fi
	echo "installed $LABEL with $n allowed login(s) (log: $log_dir/design-draft-host.log)"
	[ "$n" -gt 0 ] || echo "warning: no allowlist, every tailnet user can read the drafts" >&2
	;;
*)
	echo "usage: $0 [--print | --uninstall]" >&2
	exit 2
	;;
esac
