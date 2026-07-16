#!/usr/bin/env bash
# The core event-log lifecycle for a local branch: creation, fast-forward,
# divergence, regression, deletion, and recreation (design §5).

isolated_git init --quiet --bare backup.git
create_repository work
isolated_git -C work remote add backup ../backup.git
create_commit work first-commit
(cd work && run_everref add --remote backup >/dev/null)

FIRST_EVENT=""

test_first_run_creates_a_lineage_and_a_journal() {
	local output
	output=$(cd work && run_everref run)
	assert_contains "${output}" "[new]" "first run reports new"
	FIRST_EVENT=$(isolated_git -C backup.git for-each-ref 'refs/heads/everref/heads/main/*' --format='%(refname)')
	assert_equal "$(echo "${FIRST_EVENT}" | wc --lines)" 1 "one event after the first run"
	case "${FIRST_EVENT}" in
	*/created_*) ;;
	*) record_failure "event is not a creation: ${FIRST_EVENT}" ;;
	esac
	assert_equal "$(backup_reference_target "${FIRST_EVENT}")" "$(branch_tip work)" "lineage tip = source tip"
	record_backed_up_object "$(branch_tip work)"
	assert_equal "$(journal_length heads/main)" 1 "journal has one entry"
}

test_an_idle_run_writes_nothing() {
	local output
	output=$(cd work && run_everref run)
	assert_contains "${output}" "up to date" "idle run"
	assert_equal "$(count_backup_events 'refs/heads/everref/heads/main/')" 1 "still one event"
	assert_equal "$(journal_length heads/main)" 1 "journal unchanged"
}

test_a_new_commit_fast_forwards_the_active_lineage() {
	create_commit work second-commit
	local output
	output=$(cd work && run_everref run)
	assert_contains "${output}" "[fast-forward]" "fast-forward reported"
	assert_equal "$(count_backup_events 'refs/heads/everref/heads/main/')" 1 "same event reference"
	assert_equal "$(backup_reference_target "${FIRST_EVENT}")" "$(branch_tip work)" "lineage advanced"
	record_backed_up_object "$(branch_tip work)"
	assert_equal "$(journal_length heads/main)" 2 "journal appended"
}

test_a_history_rewrite_starts_a_new_lineage_and_freezes_the_old_one() {
	local old_tip output
	old_tip=$(branch_tip work)
	isolated_git -C work commit --quiet --amend --message "second commit rewritten"
	output=$(cd work && run_everref run 2>&1)
	assert_contains "${output}" "new lineage" "divergence reported"
	assert_contains "${output}" "frozen" "freeze warned"
	assert_equal "$(count_backup_events 'refs/heads/everref/heads/main/')" 2 "two lineages"
	assert_equal "$(backup_reference_target "${FIRST_EVENT}")" "${old_tip}" "old lineage frozen at the old tip"
	record_backed_up_object "$(branch_tip work)"
	assert_equal "$(journal_length heads/main)" 3 "journal appended"
}

test_a_backwards_reset_is_journalled_without_touching_event_references() {
	create_commit work third-commit
	(cd work && run_everref run >/dev/null)
	record_backed_up_object "$(branch_tip work)"
	isolated_git -C work reset --quiet --hard HEAD~1
	local output
	output=$(cd work && run_everref run)
	assert_contains "${output}" "regressed" "regression reported"
	assert_equal "$(count_backup_events 'refs/heads/everref/heads/main/')" 2 "no new event for a regression"
	assert_equal "$(journal_length heads/main)" 5 "journal recorded the regression"
}

test_a_repeated_regression_run_is_idempotent() {
	(cd work && run_everref run >/dev/null)
	assert_equal "$(journal_length heads/main)" 5 "no duplicate regression entry"
}

test_deleting_a_protected_branch_records_a_tombstone() {
	isolated_git -C work branch feature
	(cd work && run_everref add feature --remote backup >/dev/null && run_everref run feature >/dev/null)
	local feature_tip tombstone output
	feature_tip=$(branch_tip work feature)
	record_backed_up_object "${feature_tip}"
	isolated_git -C work branch --quiet --delete --force feature
	output=$(cd work && run_everref run feature)
	assert_contains "${output}" "deleted" "deletion reported"
	tombstone=$(isolated_git -C backup.git for-each-ref 'refs/heads/everref/heads/feature/deleted_*' --format='%(refname)')
	assert_equal "$(echo "${tombstone}" | wc --lines)" 1 "one tombstone"
	assert_equal "$(backup_reference_target "${tombstone}")" "${feature_tip}" "tombstone pins the last tip"
	output=$(cd work && run_everref status feature)
	assert_contains "${output}" "DELETED (recorded as" "status distinguishes a recorded deletion"
}

test_recreating_the_branch_starts_a_fresh_lineage() {
	isolated_git -C work branch feature
	(cd work && run_everref run feature >/dev/null)
	record_backed_up_object "$(branch_tip work feature)"
	assert_equal "$(count_backup_events 'refs/heads/everref/heads/feature/created_*')" 2 "two creations for the branch"
}

execute_test_cases \
	test_first_run_creates_a_lineage_and_a_journal \
	test_an_idle_run_writes_nothing \
	test_a_new_commit_fast_forwards_the_active_lineage \
	test_a_history_rewrite_starts_a_new_lineage_and_freezes_the_old_one \
	test_a_backwards_reset_is_journalled_without_touching_event_references \
	test_a_repeated_regression_run_is_idempotent \
	test_deleting_a_protected_branch_records_a_tombstone \
	test_recreating_the_branch_starts_a_fresh_lineage

verify_append_only_invariant
