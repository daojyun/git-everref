#!/usr/bin/env bash
# Read-only commands: status, log, list, and the dry-run guarantee.

isolated_git init --quiet --bare backup.git
create_repository work
isolated_git -C work remote add backup ../backup.git
create_commit work first-commit
(cd work && run_everref add --remote backup >/dev/null && run_everref run >/dev/null)
record_backed_up_object "$(branch_tip work)"

test_status_log_and_list_read_back_sensibly() {
	local output
	output=$(cd work && run_everref status --all 2>&1) || true
	assert_contains "${output}" "up to date" "status shows the branch"
	output=$(cd work && run_everref log main)
	assert_contains "${output}" "created_" "log lists events"
	output=$(cd work && run_everref list --porcelain)
	assert_contains "${output}" "heads/main	backup" "porcelain list"
}

test_dry_run_writes_nothing() {
	create_commit work pending-commit
	local before after output
	before=$(isolated_git -C backup.git for-each-ref | isolated_git hash-object --stdin)
	output=$(cd work && run_everref run --dry-run)
	assert_contains "${output}" "would fast-forward" "dry run reports the plan"
	after=$(isolated_git -C backup.git for-each-ref | isolated_git hash-object --stdin)
	assert_equal "${after}" "${before}" "backup untouched by dry run"
	(cd work && run_everref run >/dev/null)
	record_backed_up_object "$(branch_tip work)"
}

execute_test_cases \
	test_status_log_and_list_read_back_sensibly \
	test_dry_run_writes_nothing

verify_append_only_invariant
