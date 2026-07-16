#!/usr/bin/env bash
# Restore: rebuilding refs from the event log, point-in-time replay, and
# multi-remote reconciliation with the conflict abort (design §6, §6.1).

isolated_git init --quiet --bare backup.git
create_repository work
isolated_git -C work remote add backup ../backup.git
create_commit work first-commit
(cd work && run_everref add --remote backup >/dev/null && run_everref run >/dev/null)
record_backed_up_object "$(branch_tip work)"

# Give main a frozen lineage so the conflict test has a shared event name.
isolated_git -C work commit --quiet --amend --message "first commit rewritten"
(cd work && run_everref run >/dev/null 2>&1)
record_backed_up_object "$(branch_tip work)"

KEEPME_TIP=""

test_restore_recreates_a_deleted_local_branch_at_its_active_tip() {
	isolated_git -C work branch keepme
	(cd work && run_everref add keepme --remote backup >/dev/null && run_everref run keepme >/dev/null)
	KEEPME_TIP=$(branch_tip work keepme)
	record_backed_up_object "${KEEPME_TIP}"
	isolated_git -C work branch --quiet --delete --force keepme
	(cd work && run_everref restore >/dev/null 2>&1)
	assert_equal "$(branch_tip work keepme)" "${KEEPME_TIP}" "branch recreated"
}

test_restore_never_overwrites_an_existing_reference() {
	create_commit work ahead-of-backup
	local ahead_tip error_output
	ahead_tip=$(branch_tip work)
	error_output=$(cd work && run_everref restore 2>&1 >/dev/null) || true
	assert_contains "${error_output}" "not overwritten" "diverged branch skipped with a warning"
	assert_equal "$(branch_tip work)" "${ahead_tip}" "local branch untouched"
	(cd work && run_everref run >/dev/null)
	record_backed_up_object "$(branch_tip work)"
}

test_restore_at_replays_the_journal_in_a_fresh_clone() {
	local before_time earlier_tip later_tip
	before_time=$(date +%s)
	earlier_tip=$(branch_tip work)
	sleep 1.2
	create_commit work later-commit
	(cd work && run_everref run >/dev/null)
	later_tip=$(branch_tip work)
	record_backed_up_object "${later_tip}"

	isolated_git clone --quiet backup.git restored-full 2>/dev/null
	(cd restored-full && run_everref restore --remote origin >/dev/null 2>&1)
	assert_equal "$(isolated_git -C restored-full rev-parse refs/heads/main)" "${later_tip}" "full restore = current tip"

	isolated_git clone --quiet backup.git restored-at 2>/dev/null
	(cd restored-at && run_everref restore --remote origin --at "@${before_time}" >/dev/null 2>&1)
	assert_equal "$(isolated_git -C restored-at rev-parse refs/heads/main)" "${earlier_tip}" "--at restores the tip as of that time"
}

test_restore_include_deleted_materialises_a_tombstoned_reference() {
	isolated_git -C work branch doomed
	(cd work && run_everref add doomed --remote backup >/dev/null && run_everref run doomed >/dev/null)
	local doomed_tip
	doomed_tip=$(branch_tip work doomed)
	record_backed_up_object "${doomed_tip}"
	isolated_git -C work branch --quiet --delete --force doomed
	(cd work && run_everref run doomed >/dev/null)

	isolated_git clone --quiet backup.git restored-deleted 2>/dev/null
	(cd restored-deleted && run_everref restore --remote origin >/dev/null 2>&1)
	if isolated_git -C restored-deleted rev-parse --verify --quiet refs/heads/doomed >/dev/null; then
		record_failure "deleted ref restored without --include-deleted"
	fi
	(cd restored-deleted && run_everref restore --remote origin --include-deleted >/dev/null 2>&1)
	assert_equal "$(isolated_git -C restored-deleted rev-parse refs/heads/doomed)" "${doomed_tip}" "tombstoned ref materialised at its last tip"
}

test_multi_remote_restore_merges_a_stale_remote_and_reports_the_source() {
	isolated_git init --quiet --bare second-backup.git
	isolated_git -C work remote add second-backup ../second-backup.git
	(cd work && run_everref add main --remote second-backup >/dev/null && run_everref run >/dev/null)
	create_commit work newer-only-on-first-backup
	(cd work && run_everref rm main --remote second-backup >/dev/null &&
		run_everref run >/dev/null && run_everref add main --remote second-backup >/dev/null)
	record_backed_up_object "$(branch_tip work)"

	isolated_git -C work branch --quiet --delete --force keepme
	local output exit_code
	set +e
	output=$(cd work && run_everref restore --branches 2>&1)
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 0 "multi-remote restore exit code (output: ${output})"
	assert_contains "${output}" "from backup]" "fuller remote reported as the source"
	assert_equal "$(branch_tip work keepme)" "${KEEPME_TIP}" "restored despite one remote being stale"
}

test_conflicting_remotes_abort_restore_with_exit_3() {
	local orphan_commit frozen_event exit_code error_output
	# commit-tree has no long form for -m.
	orphan_commit=$(isolated_git -C work commit-tree "$(isolated_git -C work mktree </dev/null)" -m orphan </dev/null)
	frozen_event=$(isolated_git -C backup.git for-each-ref 'refs/heads/everref/heads/main/created_*' --format='%(refname)' | sort | head --lines=1)
	isolated_git -C work push --quiet ../second-backup.git "${orphan_commit}:${frozen_event}"
	isolated_git -C work branch --quiet --delete --force keepme

	set +e
	(cd work && run_everref restore) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 3 "conflict exit code"
	error_output=$(cd work && run_everref restore 2>&1 >/dev/null) || true
	assert_contains "${error_output}" "disagree" "conflict names the ref and remotes"
	if isolated_git -C work rev-parse --verify --quiet refs/heads/keepme >/dev/null; then
		record_failure "conflict abort still wrote a ref"
	fi
	(cd work && run_everref restore --remote backup >/dev/null 2>&1) ||
		record_failure "restore --remote should bypass the conflict"
	assert_equal "$(branch_tip work keepme)" "${KEEPME_TIP}" "single-remote restore succeeded"
	(cd work && run_everref rm main --remote second-backup >/dev/null)
	isolated_git -C work remote remove second-backup
}

test_tombstones_at_different_tips_still_merge() {
	# One remote missed a fast-forward before the branch died; the two
	# tombstones at different tips are staleness, not conflict.
	isolated_git init --quiet --bare third-backup.git
	isolated_git -C work remote add third-backup ../third-backup.git
	isolated_git -C work branch --quiet zombie main~1
	(cd work && run_everref add zombie --remote backup --remote third-backup >/dev/null &&
		run_everref run zombie >/dev/null)
	(cd work && run_everref rm zombie --remote third-backup >/dev/null) # simulate an outage
	isolated_git -C work branch --quiet --force zombie main             # fast-forward zombie
	(cd work && run_everref run zombie >/dev/null)                      # only backup sees the new tip
	(cd work && run_everref add zombie --remote third-backup >/dev/null)
	isolated_git -C work branch --quiet --delete --force zombie
	(cd work && run_everref run zombie >/dev/null) # tombstones at different tips

	local output exit_code
	set +e
	output=$(cd work && run_everref restore --branches 2>&1)
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 0 "different-tip tombstones merge, no false conflict (output: ${output})"
}

execute_test_cases \
	test_restore_recreates_a_deleted_local_branch_at_its_active_tip \
	test_restore_never_overwrites_an_existing_reference \
	test_restore_at_replays_the_journal_in_a_fresh_clone \
	test_restore_include_deleted_materialises_a_tombstoned_reference \
	test_multi_remote_restore_merges_a_stale_remote_and_reports_the_source \
	test_conflicting_remotes_abort_restore_with_exit_3 \
	test_tombstones_at_different_tips_still_merge

verify_append_only_invariant
