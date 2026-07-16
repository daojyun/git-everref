#!/usr/bin/env bash
# Entry point for the everref integration suites: drives the real binary
# against real git repositories, end to end (design §11).
set -euo pipefail

SCRIPT_DIRECTORY=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)

print_usage() {
	cat <<'USAGE'
usage: run.sh [-h | --help] [suite-file...]

Runs the everref integration suites. With no arguments, every suite_*.sh
next to this script runs in lexical order; naming files runs only those.

Filesystem and system impact
  * Everything happens inside one temporary directory created with
    mktemp --directory and removed on exit, even on failure. Each suite
    gets its own subdirectory holding its git repositories and backup
    remotes (bare repositories on local paths); no network is used.
  * XDG_CONFIG_HOME points inside the temporary directory, so systemd
    unit files land there and never in your real ~/.config; systemctl
    invocations are disabled outright via EVERREF_NO_SYSTEMCTL=1, so no
    unit is loaded, enabled, or started on your machine.
  * Git runs with GIT_CONFIG_GLOBAL and GIT_CONFIG_SYSTEM pointed at
    /dev/null, so your own git configuration is neither read nor written.
  * Hook-trigger suites spawn short-lived detached everref processes;
    they write only inside the temporary directory and finish before the
    suite does.
  * Nothing outside the temporary directory is created, modified, or
    deleted. The only file read from the repository is the prebuilt
    everref binary (EVERREF, default ./everref — run 'make build' first).
USAGE
}

case "${1:-}" in
-h | --help)
	print_usage
	exit 0
	;;
esac

EVERREF=${EVERREF:-$(pwd)/git-everref}
if [ ! -x "${EVERREF}" ]; then
	echo "git-everref binary not found at ${EVERREF} (run 'make build' first)" >&2
	exit 1
fi
export EVERREF

ROOT_DIRECTORY=$(mktemp --directory)
trap 'rm --recursive --force "${ROOT_DIRECTORY}"' EXIT

declare -a SUITE_FILES
if [ "$#" -gt 0 ]; then
	SUITE_FILES=()
	for suite_argument in "$@"; do
		SUITE_FILES+=("$(realpath --canonicalize-existing -- "${suite_argument}")")
	done
else
	SUITE_FILES=("${SCRIPT_DIRECTORY}"/suite_*.sh)
fi

FAILED_SUITE_COUNT=0
for suite_file in "${SUITE_FILES[@]}"; do
	suite_name=$(basename -- "${suite_file}" .sh)
	echo "=== ${suite_name}"
	suite_directory="${ROOT_DIRECTORY}/${suite_name}"
	mkdir --parents "${suite_directory}/xdg"

	# Each suite runs in a subshell with an isolated working directory and
	# XDG tree; a nonzero exit status means the suite failed — either its
	# assertion count, or the status of a command that aborted it under
	# errexit. The subshell must NOT run in a `||`/condition context —
	# that would silently suppress errexit for everything inside it — so
	# failure capture toggles errexit instead.
	set +e
	(
		set -euo pipefail
		cd "${suite_directory}"
		export XDG_CONFIG_HOME="${suite_directory}/xdg"
		export EVERREF_NO_SYSTEMCTL=1
		# shellcheck source=library.sh
		source "${SCRIPT_DIRECTORY}/library.sh"
		# shellcheck disable=SC1090 # suite files are enumerated dynamically
		source "${suite_file}"
		exit "${FAILURE_COUNT}"
	)
	suite_exit_status=$?
	set -e
	if [ "${suite_exit_status}" -ne 0 ]; then
		echo "suite ${suite_name} failed (exit status ${suite_exit_status})" >&2
		FAILED_SUITE_COUNT=$((FAILED_SUITE_COUNT + 1))
	fi
done

echo
if [ "${FAILED_SUITE_COUNT}" -gt 0 ]; then
	echo "INTEGRATION: ${FAILED_SUITE_COUNT} suite(s) failed" >&2
	exit 1
fi
echo "INTEGRATION: all suites passed"
