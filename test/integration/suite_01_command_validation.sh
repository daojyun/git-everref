#!/usr/bin/env bash
# Command-line validation: refusals, exit codes, and configuration errors.

isolated_git init --quiet --bare backup.git
create_repository work
isolated_git -C work remote add backup ../backup.git
create_commit work first-commit

test_add_protects_the_current_branch() {
	local output
	output=$(cd work && run_everref add --remote backup)
	assert_contains "${output}" "protecting main -> backup" "add output"
	assert_equal "$(isolated_git -C work config --get everref.heads/main.remote)" "backup" "config written"
}

test_add_refuses_unknown_remotes_missing_branches_reserved_names() {
	local exit_code
	set +e
	(cd work && run_everref add --remote nosuch) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 2 "unknown remote exit code"

	set +e
	(cd work && run_everref add nosuchbranch --remote backup) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 2 "missing branch exit code"

	isolated_git -C work branch tools/journal
	set +e
	(cd work && run_everref add tools/journal --remote backup) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 2 "reserved name exit code"
	isolated_git -C work branch --quiet --delete --force tools/journal
}

test_usage_errors_exit_2() {
	local exit_code
	set +e
	(cd work && run_everref bogus) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 2 "unknown command exit code"

	set +e
	(cd work && run_everref add main) >/dev/null 2>&1 # missing required --remote
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 2 "missing required flag exit code"
}

test_empty_config_value_is_a_config_error() {
	isolated_git -C work config --add everref.heads/ghost.remote ""
	local exit_code error_output
	set +e
	error_output=$(cd work && run_everref list 2>&1 >/dev/null)
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 2 "empty remote exit code"
	assert_contains "${error_output}" "empty remote" "message names the problem"
	isolated_git -C work config --remove-section everref.heads/ghost
}

test_shell_completion_generates() {
	if ! run_everref completion bash >/dev/null; then
		record_failure "bash completion generation failed"
	fi
}

execute_test_cases \
	test_add_protects_the_current_branch \
	test_add_refuses_unknown_remotes_missing_branches_reserved_names \
	test_usage_errors_exit_2 \
	test_empty_config_value_is_a_config_error \
	test_shell_completion_generates
