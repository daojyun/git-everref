#!/usr/bin/env bash
# expire: purely local housekeeping that deletes a branch only when every
# configured backup remote records its tip (design §12).

isolated_git init --quiet --bare backup.git
create_repository work
isolated_git -C work remote add backup ../backup.git
create_commit work first-commit
(cd work && run_everref add --remote backup >/dev/null && run_everref run >/dev/null)
record_backed_up_object "$(branch_tip work)"

test_expire_deletes_only_fully_backed_up_local_branches() {
	isolated_git -C work branch expendable
	(cd work && run_everref add expendable --remote backup >/dev/null && run_everref run expendable >/dev/null)
	record_backed_up_object "$(branch_tip work expendable)"
	(cd work && run_everref expire expendable >/dev/null)
	if isolated_git -C work rev-parse --verify --quiet refs/heads/expendable >/dev/null; then
		record_failure "expire did not delete the backed-up branch"
	fi
}

test_expire_refuses_a_branch_whose_tip_is_not_recorded() {
	isolated_git -C work branch not-backed
	(cd work && run_everref add not-backed --remote backup >/dev/null)
	isolated_git -C work commit --quiet --allow-empty --message bump
	isolated_git -C work branch --quiet --force not-backed HEAD
	local exit_code
	set +e
	(cd work && run_everref expire not-backed) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 1 "expire refuses an unrecorded tip"
	if ! isolated_git -C work rev-parse --verify --quiet refs/heads/not-backed >/dev/null; then
		record_failure "refused branch was deleted anyway"
	fi
	isolated_git -C work branch --quiet --delete --force not-backed
	(cd work && run_everref rm not-backed >/dev/null 2>&1) || true
}

test_expire_refuses_a_branch_checked_out_in_any_worktree() {
	isolated_git -C work branch worktree-branch
	(cd work && run_everref add worktree-branch --remote backup >/dev/null && run_everref run worktree-branch >/dev/null)
	record_backed_up_object "$(branch_tip work worktree-branch)"
	isolated_git -C work worktree add --quiet ../linked-worktree worktree-branch
	local exit_code
	set +e
	(cd work && run_everref expire worktree-branch) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 2 "worktree-checked-out branch refused"
	if ! isolated_git -C work rev-parse --verify --quiet refs/heads/worktree-branch >/dev/null; then
		record_failure "worktree branch was deleted anyway"
	fi
	isolated_git -C work worktree remove ../linked-worktree
}

test_expire_before_prunes_mirror_references_and_old_logs() {
	mkdir --parents work/.git/everref/logs
	touch --date '400 days ago' work/.git/everref/logs/run-old.log
	touch work/.git/everref/logs/run-new.log
	(cd work && run_everref expire --before '1 year ago' >/dev/null)
	if [ -f work/.git/everref/logs/run-old.log ]; then
		record_failure "old log not pruned"
	fi
	if [ ! -f work/.git/everref/logs/run-new.log ]; then
		record_failure "recent log pruned"
	fi
	assert_equal "$(isolated_git -C work for-each-ref 'refs/everref/mirror' --format='%(refname)' | wc --lines)" 0 "mirror refs pruned"
}

execute_test_cases \
	test_expire_deletes_only_fully_backed_up_local_branches \
	test_expire_refuses_a_branch_whose_tip_is_not_recorded \
	test_expire_refuses_a_branch_checked_out_in_any_worktree \
	test_expire_before_prunes_mirror_references_and_old_logs

verify_append_only_invariant
