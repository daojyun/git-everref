#!/usr/bin/env bash
# Two clones racing at one backup remote: git's non-fast-forward rejection
# plus re-decision from fresh remote state means at worst an extra lineage,
# never loss (design §3).

isolated_git init --quiet --bare backup.git
create_repository work
isolated_git -C work remote add backup ../backup.git
create_commit work first-commit
(cd work && run_everref add --remote backup >/dev/null && run_everref run >/dev/null)
record_backed_up_object "$(branch_tip work)"

test_two_clones_backing_up_to_the_same_remote_never_lose_data() {
	isolated_git clone --quiet work second-clone 2>/dev/null
	isolated_git -C second-clone config user.name tester
	isolated_git -C second-clone config user.email tester@invalid
	isolated_git -C second-clone remote add backup ../backup.git
	(cd second-clone && run_everref add main --remote backup >/dev/null)

	create_commit second-clone divergent-in-second-clone
	create_commit work divergent-in-work

	# A genuine race: both clones decide and push at the same time; a lost
	# push must be re-decided from fresh remote state and still succeed.
	local first_process second_process
	(cd second-clone && run_everref run >../second-clone-run.log 2>&1) &
	first_process=$!
	(cd work && run_everref run >../work-run.log 2>&1) &
	second_process=$!
	wait "${first_process}" || record_failure "second clone's concurrent run failed: $(cat second-clone-run.log)"
	wait "${second_process}" || record_failure "work's concurrent run failed: $(cat work-run.log)"
	record_backed_up_object "$(branch_tip second-clone)"
	record_backed_up_object "$(branch_tip work)"

	# Settle: which lineage ended up active is racy; a follow-up run from
	# work converges deterministically.
	(cd work && run_everref run >/dev/null 2>&1)
	record_backed_up_object "$(branch_tip work)"
}

test_reset_removes_all_config_and_nothing_else() {
	(cd second-clone && run_everref reset >/dev/null)
	assert_equal "$(isolated_git -C second-clone config --get-regexp '^everref' | wc --lines)" 0 "config gone"
	assert_equal "$(isolated_git -C second-clone status --porcelain | wc --lines)" 0 "working tree untouched"
}

execute_test_cases \
	test_two_clones_backing_up_to_the_same_remote_never_lose_data \
	test_reset_removes_all_config_and_nothing_else

verify_append_only_invariant
