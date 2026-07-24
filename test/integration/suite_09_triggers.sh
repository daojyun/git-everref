#!/usr/bin/env bash
# The trigger reconciler: hook blocks, systemd unit files, drift healing,
# orphan self-removal, and background-failure surfacing (design §8, §9).
# systemctl never runs (EVERREF_NO_SYSTEMCTL=1); unit files are asserted
# directly, per design §11.

isolated_git init --quiet --bare backup.git
create_repository work
isolated_git -C work remote add backup ../backup.git
create_commit work first-commit
(cd work && run_everref add --remote backup >/dev/null && run_everref run >/dev/null)
record_backed_up_object "$(branch_tip work)"

UNIT_DIRECTORY="${XDG_CONFIG_HOME}/systemd/user"

count_timer_units() {
	find "${UNIT_DIRECTORY}" -maxdepth 1 -name 'everref-*.timer' 2>/dev/null | wc --lines
}

test_post_commit_trigger_installs_a_hook_and_backs_up_automatically() {
	(cd work && run_everref add main --remote backup --trigger post-commit >/dev/null)
	local hook_file
	hook_file="work/.git/hooks/post-commit"
	if [ ! -x "${hook_file}" ]; then
		record_failure "post-commit hook not installed or not executable"
	fi
	grep --quiet "everref managed block" "${hook_file}" || record_failure "hook lacks the managed block"
	create_commit work automatic-commit
	wait_for_backup_tip main "$(branch_tip work)" || record_failure "hook-triggered detached backup never arrived"
	record_backed_up_object "$(branch_tip work)"
}

test_pre_push_trigger_preserves_an_existing_hook_and_fires_for_pushed_branches() {
	cat >work/.git/hooks/pre-push <<'HOOK'
#!/bin/sh
touch .git/custom-pre-push-ran
HOOK
	chmod +x work/.git/hooks/pre-push
	isolated_git -C work branch feature
	(cd work && run_everref add feature --remote backup --trigger pre-push >/dev/null)
	grep --quiet "custom-pre-push-ran" work/.git/hooks/pre-push || record_failure "custom hook content lost"
	grep --quiet "everref managed block" work/.git/hooks/pre-push || record_failure "block not appended"
	isolated_git init --quiet --bare publish.git
	isolated_git -C work push --quiet ../publish.git feature
	if [ ! -f work/.git/custom-pre-push-ran ]; then
		record_failure "custom hook part did not run"
	fi
	wait_for_backup_tip feature "$(branch_tip work feature)" || record_failure "pre-push detached backup never arrived"
	record_backed_up_object "$(branch_tip work feature)"
}

test_removing_the_last_trigger_removes_the_block_keeps_custom_content() {
	(cd work && run_everref rm feature --trigger pre-push >/dev/null)
	if grep --quiet "everref managed block" work/.git/hooks/pre-push; then
		record_failure "pre-push block not removed"
	fi
	grep --quiet "custom-pre-push-ran" work/.git/hooks/pre-push || record_failure "custom pre-push content lost"
	(cd work && run_everref rm main --trigger post-commit >/dev/null)
	if [ -f work/.git/hooks/post-commit ]; then
		record_failure "everref-only post-commit hook file not deleted"
	fi
}

test_reference_transaction_trigger_is_rejected_for_local_branches() {
	local exit_code
	set +e
	(cd work && run_everref add main --remote backup --trigger reference-transaction) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 2 "bridged-only trigger on a local branch exit code"
}

test_reference_transaction_trigger_backs_up_a_bridged_branch_on_fetch() {
	isolated_git init --quiet --bare source.git
	create_repository source-work
	create_commit source-work upstream-first
	isolated_git -C source-work push --quiet ../source.git main
	isolated_git -C work remote add origin ../source.git
	# Prime the remote-tracking refs (and origin/HEAD) before the trigger
	# exists, so the watched fetch below commits exactly one transaction.
	isolated_git -C work fetch --quiet origin
	(cd work && run_everref add origin/main --remote backup --trigger reference-transaction >/dev/null)
	local hook_file="work/.git/hooks/reference-transaction"
	if [ ! -x "${hook_file}" ]; then
		record_failure "reference-transaction hook not installed or not executable"
	fi
	grep --quiet "everref managed block" "${hook_file}" || record_failure "hook lacks the managed block"

	create_commit source-work upstream-second
	isolated_git -C source-work push --quiet ../source.git main
	local detached_logs_before
	detached_logs_before=$(find work/.git/everref/logs -type f 2>/dev/null | wc --lines)
	isolated_git -C work fetch --quiet origin
	wait_for_backup_tip_for_path "remotes/origin/main" "$(branch_tip source-work)" ||
		record_failure "fetch-triggered bridged backup never arrived"
	record_backed_up_object "$(branch_tip source-work)"

	# everref's own fetch during that run updates the same remote-tracking
	# ref; a recursion bug would spawn further detached runs. Exactly one
	# new log means exactly one spawn.
	sleep 1
	local detached_logs_after
	detached_logs_after=$(find work/.git/everref/logs -type f 2>/dev/null | wc --lines)
	assert_equal "$((detached_logs_after - detached_logs_before))" 1 "one detached run per watched fetch, no recursion"
}

test_removing_the_reference_transaction_trigger_removes_the_hook() {
	(cd work && run_everref rm origin/main --trigger reference-transaction >/dev/null)
	if [ -f work/.git/hooks/reference-transaction ]; then
		record_failure "everref-only reference-transaction hook file not deleted"
	fi
	(cd work && run_everref rm origin/main >/dev/null)
}

test_reference_transaction_block_survives_a_nounset_user_hook() {
	# Regression guard: a user hook enabling `set -u` above the appended
	# everref block once made every expansion of an unset guard variable
	# fatal — and a nonzero exit in the hook's `prepared` state aborts the
	# user's ref transaction, so ordinary commits failed repo-wide.
	printf '#!/bin/sh\nset -u\n' >work/.git/hooks/reference-transaction
	chmod +x work/.git/hooks/reference-transaction
	(cd work && run_everref add origin/main --remote backup --trigger reference-transaction >/dev/null)
	create_commit work nounset-probe ||
		record_failure "a local commit failed under a set -u reference-transaction hook"
	grep --quiet 'set -u' work/.git/hooks/reference-transaction ||
		record_failure "user set -u content lost"
	(cd work && run_everref rm origin/main >/dev/null)
	rm --force work/.git/hooks/reference-transaction
}

test_a_schedule_materialises_as_a_systemd_unit_pair() {
	(cd work && run_everref add main --remote backup --schedule hourly >/dev/null)
	assert_equal "$(count_timer_units)" 1 "one timer unit"
	local timer_file service_file
	timer_file=$(ls "${UNIT_DIRECTORY}"/everref-*.timer)
	grep --quiet 'OnCalendar=hourly' "${timer_file}" || record_failure "timer lacks the cadence"
	grep --quiet 'Persistent=true' "${timer_file}" || record_failure "timer not persistent"
	service_file="${timer_file%.timer}.service"
	grep --quiet 'run --schedule' "${service_file}" || record_failure "service does not invoke run --schedule"
	grep --quiet "$(pwd)/work" "${service_file}" || record_failure "service lacks the repository path"
}

test_changing_the_cadence_replaces_the_unit_pair() {
	(cd work && run_everref add main --remote backup --schedule daily >/dev/null)
	assert_equal "$(count_timer_units)" 1 "still exactly one timer"
	grep --quiet 'OnCalendar=daily' "${UNIT_DIRECTORY}"/everref-*.timer || record_failure "cadence not updated"
}

test_run_schedule_backs_up_exactly_the_matching_branches() {
	create_commit work scheduled-commit
	(cd work && run_everref run --schedule daily >/dev/null)
	assert_equal "$(backup_reference_target "$(newest_created_event main)")" "$(branch_tip work)" "scheduled run backed the branch up"
	record_backed_up_object "$(branch_tip work)"
	(cd work && run_everref run --schedule hourly >/dev/null 2>&1) ||
		record_failure "a dropped cadence firing must exit 0"
}

test_reconciliation_heals_drift_from_a_read_only_command() {
	rm --force "${UNIT_DIRECTORY}"/everref-*
	(cd work && run_everref list >/dev/null 2>&1)
	assert_equal "$(count_timer_units)" 1 "unit regenerated by 'list'"
}

test_a_timer_firing_for_a_deleted_repository_removes_its_own_units() {
	create_repository temporary-repository
	isolated_git -C temporary-repository remote add backup ../backup.git
	create_commit temporary-repository throwaway
	(cd temporary-repository && run_everref add --remote backup --schedule hourly >/dev/null)
	assert_equal "$(count_timer_units)" 2 "second repository's timer present"
	rm --recursive --force temporary-repository
	run_everref -C "$(pwd)/temporary-repository" run --schedule hourly >/dev/null 2>&1 ||
		record_failure "orphan firing must exit 0"
	assert_equal "$(count_timer_units)" 1 "orphaned unit removed itself"
}

test_hooks_embed_the_invocation_path_not_its_resolved_target() {
	# Package managers such as Nix profiles and Homebrew install the
	# binary behind a stable symlink whose target changes on upgrade.
	# The hook must record the symlink — the path that survives — not
	# the versioned target it happens to resolve to today.
	mkdir --parents profile-bin
	ln --symbolic --force "${EVERREF}" profile-bin/git-everref
	local link
	link="$(pwd)/profile-bin/git-everref"
	create_repository symlinked-repository
	# A branch name of its own keeps this repository's events apart from
	# the other repositories sharing backup.git.
	isolated_git -C symlinked-repository branch --move main symlinked-main
	isolated_git -C symlinked-repository remote add backup ../backup.git
	create_commit symlinked-repository symlinked
	(cd symlinked-repository && EVERREF="${link}" run_everref add --remote backup --trigger post-commit >/dev/null)
	local hook_file
	hook_file="symlinked-repository/.git/hooks/post-commit"
	grep --quiet --fixed-strings "'${link}'" "${hook_file}" ||
		record_failure "hook does not embed the invocation symlink"
	if grep --quiet --fixed-strings "'${EVERREF}'" "${hook_file}"; then
		record_failure "hook embeds the resolved target instead of the invocation symlink"
	fi
	# Fire the trigger: the detached child reconciles too, and must not
	# rewrite the artifacts back to the resolved target.
	create_commit symlinked-repository symlinked-again
	wait_for_backup_tip symlinked-main "$(branch_tip symlinked-repository symlinked-main)" ||
		record_failure "symlink-installed hook never delivered a backup"
	record_backed_up_object "$(branch_tip symlinked-repository symlinked-main)"
	grep --quiet --fixed-strings "'${link}'" "${hook_file}" ||
		record_failure "triggered run lost the invocation symlink from the hook"
	if grep --quiet --fixed-strings "'${EVERREF}'" "${hook_file}"; then
		record_failure "triggered run rewrote the hook to the resolved target"
	fi
}

test_a_moved_repository_retires_its_old_units_on_the_next_command() {
	create_repository movable-repository
	isolated_git -C movable-repository remote add backup ../backup.git
	create_commit movable-repository movable
	(cd movable-repository && run_everref add --remote backup --schedule weekly >/dev/null)
	local timers_before
	timers_before=$(count_timer_units)
	mv movable-repository moved-repository
	(cd moved-repository && run_everref list >/dev/null 2>&1)
	assert_equal "$(count_timer_units)" "${timers_before}" "moved repository: same timer count, no orphan pair"
	grep --quiet "moved-repository" "${UNIT_DIRECTORY}"/everref-*.timer || record_failure "regenerated unit lacks the new path"
	if grep --recursive --quiet "$(pwd)/movable-repository" "${UNIT_DIRECTORY}" 2>/dev/null; then
		record_failure "a unit still points at the pre-move path"
	fi
	(cd moved-repository && run_everref reset >/dev/null 2>&1)
}

test_a_broken_hook_degrades_read_only_commands_to_a_warning() {
	(cd work && run_everref add main --remote backup --trigger post-commit >/dev/null)
	printf '#!/usr/bin/env python3\nprint("not shell")\n' >work/.git/hooks/post-commit
	local exit_code error_output
	set +e
	error_output=$(cd work && run_everref list 2>&1 >/dev/null)
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 0 "list survives a hook needing manual attention"
	assert_contains "${error_output}" "reconciliation postponed" "list warns instead of aborting"
	(cd work && run_everref status >/dev/null 2>&1) || record_failure "status must survive a broken hook"
	set +e
	(cd work && run_everref run) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 1 "a mutating command still insists on reconciliation"
	rm --force work/.git/hooks/post-commit
}

test_a_failed_background_run_is_surfaced_and_cleared() {
	echo boom >work/.git/everref/last-run.log
	local error_output
	error_output=$(cd work && run_everref list 2>&1 >/dev/null)
	assert_contains "${error_output}" "background backup failed" "stale failure surfaced on a foreground command"
	(cd work && run_everref run >/dev/null 2>&1)
	if [ -f work/.git/everref/last-run.log ]; then
		record_failure "failure marker not cleared by a successful run"
	fi
}

test_reset_removes_hooks_timers_and_config_together() {
	(cd work && run_everref reset >/dev/null)
	assert_equal "$(isolated_git -C work config --get-regexp '^everref' | wc --lines)" 0 "config gone"
	if [ -f work/.git/hooks/post-commit ]; then
		record_failure "post-commit hook survived reset"
	fi
	if grep --quiet "everref managed block" work/.git/hooks/pre-push; then
		record_failure "pre-push block survived reset"
	fi
	assert_equal "$(count_timer_units)" 0 "timer units survived reset"
}

execute_test_cases \
	test_post_commit_trigger_installs_a_hook_and_backs_up_automatically \
	test_pre_push_trigger_preserves_an_existing_hook_and_fires_for_pushed_branches \
	test_removing_the_last_trigger_removes_the_block_keeps_custom_content \
	test_reference_transaction_trigger_is_rejected_for_local_branches \
	test_reference_transaction_trigger_backs_up_a_bridged_branch_on_fetch \
	test_removing_the_reference_transaction_trigger_removes_the_hook \
	test_reference_transaction_block_survives_a_nounset_user_hook \
	test_a_schedule_materialises_as_a_systemd_unit_pair \
	test_changing_the_cadence_replaces_the_unit_pair \
	test_run_schedule_backs_up_exactly_the_matching_branches \
	test_reconciliation_heals_drift_from_a_read_only_command \
	test_a_timer_firing_for_a_deleted_repository_removes_its_own_units \
	test_hooks_embed_the_invocation_path_not_its_resolved_target \
	test_a_moved_repository_retires_its_old_units_on_the_next_command \
	test_a_broken_hook_degrades_read_only_commands_to_a_warning \
	test_a_failed_background_run_is_surfaced_and_cleared \
	test_reset_removes_hooks_timers_and_config_together

verify_append_only_invariant
