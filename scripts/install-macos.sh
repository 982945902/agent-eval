#!/bin/bash
# Install only this user's read-only consumer. Disabling it keeps its local journal.
set -euo pipefail
umask 077
label=local.agent-eval
scope="gui/$(id -u)"
root="$HOME/.local/share/agent-eval"
cli="$HOME/.local/bin/agent-eval"
plist="$HOME/Library/LaunchAgents/$label.plist"
if [[ ${1:-} == disable ]]; then
    if launchctl print "$scope/$label" >/dev/null 2>&1; then launchctl bootout "$scope/$label"; fi
    if [[ -f "$plist" ]]; then mv "$plist" "$root/disabled.plist"; fi
    exit 0
fi
cd "$(dirname "$0")/.."
[[ -x bin/agent-eval ]]
telemetry=$(command -v agent-telemetry)
if [[ -e "$cli" && ! -L "$cli" ]] || [[ -L "$cli" && $(readlink "$cli") != "$root/agent-eval" ]]; then
    echo "refusing to overwrite $cli" >&2; exit 1
fi
mkdir -p "$root" "$(dirname "$plist")" "$(dirname "$cli")"
staging=$(mktemp -d "$root/.install.XXXXXXXX")
trap 'rm -f "$staging/app" "$staging/app.plist"; rmdir "$staging"' EXIT
install -m 700 bin/agent-eval "$staging/app"
file="$staging/app.plist"
plutil -create xml1 "$file"
plutil -insert Label -string "$label" "$file"
plutil -insert ProgramArguments -json "$(node -p 'JSON.stringify(process.argv.slice(1))' -- "$cli" serve)" "$file"
plutil -insert EnvironmentVariables -dictionary "$file"
plutil -insert EnvironmentVariables.PATH -string "$(dirname "$telemetry"):$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin" "$file"
plutil -insert KeepAlive -bool YES "$file"
plutil -insert ThrottleInterval -integer 15 "$file"
plutil -insert StandardErrorPath -string "$root/service.log" "$file"
plutil -lint "$file"
# bootout can return before launchd has removed the old label. For ordinary
# binary upgrades keep the registration and restart it after the atomic swap.
restart=false
unload_service() {
    launchctl bootout "$scope/$label"
    local attempt
    for ((attempt=0; attempt<100; attempt++)); do
        if ! launchctl print "$scope/$label" >/dev/null 2>&1; then return 0; fi
        sleep 0.1
    done
    echo "Timed out unloading $label" >&2
    return 1
}
start_service() {
    if $restart; then launchctl kickstart -k "$scope/$label"
    else launchctl bootstrap "$scope" "$plist"; fi
}
if launchctl print "$scope/$label" >/dev/null 2>&1; then
    if cmp -s "$file" "$plist"; then restart=true; else unload_service; fi
fi
if [[ -f "$root/agent-eval" ]]; then ln -f "$root/agent-eval" "$root/previous"; fi
if [[ -f "$plist" ]]; then mv -f "$plist" "$root/previous.plist"; fi
mv "$staging/app" "$root/agent-eval"
if [[ ! -L "$cli" ]]; then ln -s "$root/agent-eval" "$cli"; fi
mv "$file" "$plist"
if ! start_service || ! curl --noproxy '*' --retry-connrefused --retry 5 --retry-delay 1 --max-time 3 -fsS http://127.0.0.1:17322/health; then
    if ! $restart && launchctl print "$scope/$label" >/dev/null 2>&1; then unload_service; fi
    mv -f "$plist" "$root/disabled.plist"
    if [[ -f "$root/previous" && -f "$root/previous.plist" ]]; then
        mv -f "$root/previous" "$root/agent-eval"
        mv -f "$root/previous.plist" "$plist"
        start_service
    fi
    exit 1
fi
