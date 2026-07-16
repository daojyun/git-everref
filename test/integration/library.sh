#!/usr/bin/env bash
# Shared helpers for the everref integration suites. Every suite file runs
# in its own temporary directory (created by run.sh) with backup remotes as
# bare repositories on local paths, so no test touches the network or
# anything outside that directory.

# ------------------------------------------------------------ test protocol

FAILURE_COUNT=0
CURRENT_TEST_CASE=""

begin_test_case() {
	CURRENT_TEST_CASE="$1"
	echo "--- ${CURRENT_TEST_CASE}"
}

record_failure() {
	echo "FAIL(${CURRENT_TEST_CASE}): $*" >&2
	FAILURE_COUNT=$((FAILURE_COUNT + 1))
}

assert_equal() { # actual expected label
	if [ "$1" != "$2" ]; then
		record_failure "$3: got '$1', want '$2'"
	fi
}

assert_contains() { # haystack needle label
	case "$1" in
	*"$2"*) ;;
	*) record_failure "$3: '$2' not found in output:
$1" ;;
	esac
}

# execute_test_cases runs the named functions in order, deriving a readable
# case name from each function name.
execute_test_cases() {
	local function_name
	for function_name in "$@"; do
		begin_test_case "${function_name#test_}"
		"${function_name}"
	done
}

# ------------------------------------------------------------ git fixtures

# isolated_git never reads the developer's global or system configuration.
isolated_git() {
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null git "$@"
}

# run_everref invokes the binary under test with the same isolation.
run_everref() {
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null "${EVERREF}" "$@"
}

create_repository() { # directory
	isolated_git init --quiet --initial-branch=main "$1"
	isolated_git -C "$1" config user.name tester
	isolated_git -C "$1" config user.email tester@invalid
}

create_commit() { # repository message
	echo "$2 ${RANDOM}" >>"$1/file.txt"
	isolated_git -C "$1" add file.txt
	isolated_git -C "$1" commit --quiet --message "$2"
}

branch_tip() { # repository [branch]
	isolated_git -C "$1" rev-parse "refs/heads/${2:-main}"
}

# ------------------------------------------------------------ backup checks
#
# These helpers assume the suite created its backup remote at ./backup.git,
# the convention every suite file follows.

backup_reference_target() { # reference -> object id, or empty when absent
	isolated_git -C backup.git rev-parse --verify --quiet "$1" 2>/dev/null || true
}

count_backup_events() { # for-each-ref pattern
	isolated_git -C backup.git for-each-ref "$1" --format='%(refname)' | wc --lines
}

journal_length() { # canonical ref path
	local head
	head=$(backup_reference_target "refs/heads/everref/journal/$1/journal")
	if [ -n "${head}" ]; then
		isolated_git -C backup.git rev-list --count "${head}"
	else
		echo 0
	fi
}

newest_created_event_for_path() { # canonical ref path -> newest created_ event reference
	isolated_git -C backup.git for-each-ref "refs/heads/everref/$1/*" --format='%(refname)' |
		grep '/created_' | sort --field-separator=_ --key=2 --numeric-sort | tail --lines=1
}

newest_created_event() { # branch -> newest created_ event reference
	newest_created_event_for_path "heads/$1"
}

wait_for_backup_tip_for_path() { # canonical ref path, tip — poll for a detached run to land
	local attempt
	for ((attempt = 0; attempt < 150; attempt++)); do
		if [ "$(backup_reference_target "$(newest_created_event_for_path "$1")")" = "$2" ]; then
			return 0
		fi
		sleep 0.1
	done
	return 1
}

wait_for_backup_tip() { # branch tip — poll for a detached run to land
	wait_for_backup_tip_for_path "heads/$1" "$2"
}

# ------------------------------------------------------------ the invariant
#
# Every object id a suite records via record_backed_up_object must remain
# reachable on the backup at the end of the suite — the core guarantee
# (design §4).

RECORDED_OBJECT_IDS="recorded-object-ids"
: >"${RECORDED_OBJECT_IDS}"

record_backed_up_object() {
	echo "$1" >>"${RECORDED_OBJECT_IDS}"
}

verify_append_only_invariant() {
	begin_test_case "every recorded object stays reachable on the backup"
	local object_id
	isolated_git -C backup.git rev-list --all >all-reachable-objects
	while read -r object_id; do
		if ! grep --quiet "${object_id}" all-reachable-objects; then
			record_failure "recorded commit ${object_id} is no longer reachable"
		fi
	done <"${RECORDED_OBJECT_IDS}"
	if ! isolated_git -C backup.git fsck --full --strict >/dev/null 2>&1; then
		record_failure "backup repository fails fsck"
	fi
}
