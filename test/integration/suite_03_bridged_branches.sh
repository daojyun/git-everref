#!/usr/bin/env bash
# Bridged refs: a branch of a fetch remote carried into the backup through
# this clone (design §2.1). An unreachable source is never a deletion.

isolated_git init --quiet --bare backup.git
isolated_git init --quiet --bare source.git
create_repository source-work
create_commit source-work upstream-first
isolated_git -C source-work push --quiet ../source.git main

create_repository work
create_commit work local-first
isolated_git -C work remote add backup ../backup.git
isolated_git -C work remote add origin ../source.git

BRIDGED_EVENT=""

test_a_bridged_branch_is_fetched_and_backed_up() {
	(cd work && run_everref add origin/main --remote backup >/dev/null && run_everref run origin/main >/dev/null)
	BRIDGED_EVENT=$(isolated_git -C backup.git for-each-ref 'refs/heads/everref/remotes/origin/main/*' --format='%(refname)')
	assert_equal "$(echo "${BRIDGED_EVENT}" | wc --lines)" 1 "bridged lineage created"
	assert_equal "$(backup_reference_target "${BRIDGED_EVENT}")" "$(branch_tip source-work)" "bridged tip backed up"
	record_backed_up_object "$(branch_tip source-work)"
}

test_upstream_movement_flows_through_the_bridge() {
	create_commit source-work upstream-second
	isolated_git -C source-work push --quiet ../source.git main
	(cd work && run_everref run origin/main >/dev/null)
	assert_equal "$(backup_reference_target "${BRIDGED_EVENT}")" "$(branch_tip source-work)" "bridge fast-forwarded"
	record_backed_up_object "$(branch_tip source-work)"
}

test_an_unreachable_source_is_an_error_never_a_deletion() {
	mv source.git source.git.away
	local exit_code
	set +e
	(cd work && run_everref run origin/main) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 1 "outage exit code"
	assert_equal "$(count_backup_events 'refs/heads/everref/remotes/origin/main/deleted_*')" 0 "no tombstone for an outage"
	mv source.git.away source.git
}

test_a_branch_deleted_on_the_source_records_a_real_deletion() {
	isolated_git -C source.git update-ref -d refs/heads/main
	(cd work && run_everref run origin/main >/dev/null)
	assert_equal "$(count_backup_events 'refs/heads/everref/remotes/origin/main/deleted_*')" 1 "tombstone for a real deletion"
}

test_hook_triggers_are_rejected_for_bridged_refs() {
	local exit_code
	set +e
	(cd work && run_everref add origin/main --remote backup --trigger post-commit) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 2 "bridged trigger exit code"
}

execute_test_cases \
	test_a_bridged_branch_is_fetched_and_backed_up \
	test_upstream_movement_flows_through_the_bridge \
	test_an_unreachable_source_is_an_error_never_a_deletion \
	test_a_branch_deleted_on_the_source_records_a_real_deletion \
	test_hook_triggers_are_rejected_for_bridged_refs

verify_append_only_invariant
