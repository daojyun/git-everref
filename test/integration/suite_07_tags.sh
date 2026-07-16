#!/usr/bin/env bash
# Tag backup: local and bridged tag sources, re-tag freezing, tombstones,
# restore of tags, and the exact-identity conflict rule (design §2.1, §7).

isolated_git init --quiet --bare backup.git
create_repository work
isolated_git -C work remote add backup ../backup.git
create_commit work first-commit
create_commit work second-commit
create_commit work third-commit
(cd work && run_everref add --remote backup >/dev/null && run_everref run >/dev/null)
record_backed_up_object "$(branch_tip work)"

count_tag_events() { # for-each-ref pattern under refs/tags/everref/
	isolated_git -C backup.git for-each-ref "refs/tags/everref/$1" --format='%(refname)' | wc --lines
}

ANNOTATED_TAG_OBJECT=""

test_local_tags_are_backed_up_with_annotation_preserved() {
	isolated_git -C work tag --annotate annotated-tag --message "an annotated tag"
	isolated_git -C work tag lightweight-tag
	(cd work && run_everref tags --remote backup on >/dev/null)
	(cd work && run_everref run >/dev/null 2>&1)
	ANNOTATED_TAG_OBJECT=$(isolated_git -C work rev-parse refs/tags/annotated-tag)
	assert_equal "$(count_tag_events 'tags/annotated-tag/created_*')" 1 "annotated tag lineage"
	local event_reference
	event_reference=$(isolated_git -C backup.git for-each-ref 'refs/tags/everref/tags/annotated-tag/created_*' --format='%(refname)')
	assert_equal "$(isolated_git -C backup.git rev-parse "${event_reference}")" "${ANNOTATED_TAG_OBJECT}" "the tag object itself is recorded"
	assert_equal "$(count_tag_events 'tags/lightweight-tag/created_*')" 1 "lightweight tag lineage"
	record_backed_up_object "$(isolated_git -C work rev-parse 'refs/tags/annotated-tag^{commit}')"
}

test_a_moved_tag_freezes_the_old_lineage_a_deleted_tag_gets_a_tombstone() {
	isolated_git -C work tag --force lightweight-tag HEAD~1 >/dev/null 2>&1
	(cd work && run_everref run >/dev/null 2>&1)
	assert_equal "$(count_tag_events 'tags/lightweight-tag/created_*')" 2 "re-tag starts a new lineage"
	isolated_git -C work tag --delete annotated-tag >/dev/null
	(cd work && run_everref run >/dev/null 2>&1)
	assert_equal "$(count_tag_events 'tags/annotated-tag/deleted_*')" 1 "deleted tag tombstoned"
}

test_bridged_tags_flow_through_the_mirror_namespace() {
	isolated_git init --quiet --bare source.git
	create_repository source-work
	create_commit source-work upstream-commit
	isolated_git -C source-work tag upstream-tag
	isolated_git -C source-work push --quiet ../source.git main upstream-tag
	isolated_git -C work remote add origin ../source.git
	(cd work && run_everref tags --remote backup on --source origin >/dev/null)
	(cd work && run_everref run >/dev/null 2>&1)
	assert_equal "$(count_tag_events 'remotes/origin/tags/upstream-tag/created_*')" 1 "bridged tag lineage"
	if isolated_git -C work rev-parse --verify --quiet refs/tags/upstream-tag >/dev/null; then
		record_failure "bridged tag leaked into local refs/tags"
	fi
	record_backed_up_object "$(isolated_git -C source-work rev-parse upstream-tag)"
}

test_restore_materialises_tags_and_never_overwrites_a_different_one() {
	isolated_git clone --quiet backup.git restored-tags 2>/dev/null
	(cd restored-tags && run_everref restore --remote origin --tags --include-deleted >/dev/null 2>&1)
	assert_equal "$(isolated_git -C restored-tags rev-parse refs/tags/annotated-tag)" "${ANNOTATED_TAG_OBJECT}" "annotated tag restored intact"

	isolated_git -C work tag conflicting-tag HEAD~1
	(cd work && run_everref run >/dev/null 2>&1)
	# Occupy the name locally with a guaranteed-different object (the
	# annotated tag object, never equal to the conflicting tag's commit).
	isolated_git -C restored-tags tag conflicting-tag refs/tags/annotated-tag
	local error_output
	error_output=$(cd restored-tags && run_everref restore --remote origin --tags 2>&1 >/dev/null) || true
	assert_contains "${error_output}" "not overwritten" "existing different tag skipped with a warning"
}

test_divergent_annotated_tags_across_backup_remotes_conflict() {
	isolated_git init --quiet --bare second-backup.git
	isolated_git -C work remote add second-backup ../second-backup.git
	local shared_commit
	shared_commit=$(isolated_git -C work rev-parse HEAD~2)
	isolated_git -C work tag --annotate divergent-tag --message "annotation one" "${shared_commit}"
	(cd work && run_everref run >/dev/null 2>&1) # records object ONE on backup
	isolated_git -C work tag --delete divergent-tag >/dev/null
	isolated_git -C work tag --annotate divergent-tag --message "annotation two" "${shared_commit}"
	isolated_git -C work push --quiet ../second-backup.git \
		"refs/tags/divergent-tag:refs/tags/everref/tags/divergent-tag/created_9999999999"

	isolated_git clone --quiet backup.git restored-divergent 2>/dev/null
	isolated_git -C restored-divergent remote add second-backup ../second-backup.git
	isolated_git -C restored-divergent config everref.heads/placeholder.remote origin
	isolated_git -C restored-divergent config --add everref.heads/placeholder.remote second-backup
	local exit_code
	set +e
	(cd restored-divergent && run_everref restore --tags) >/dev/null 2>&1
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 3 "different tag objects at one commit must conflict"

	isolated_git -C work tag --delete divergent-tag >/dev/null
	(cd work && run_everref run >/dev/null 2>&1)
	isolated_git -C work remote remove second-backup
}

test_a_reserved_component_tag_name_warns_without_failing_the_run() {
	isolated_git -C work tag tools/journal
	local exit_code error_output
	set +e
	error_output=$(cd work && run_everref run 2>&1 >/dev/null)
	exit_code=$?
	set -e
	assert_equal "${exit_code}" 0 "reserved tag name must not fail the run"
	assert_contains "${error_output}" "reserved component" "reserved tag warned about"
	isolated_git -C work tag --delete tools/journal >/dev/null
}

test_a_targeted_run_skips_tag_sources_a_default_run_includes_them() {
	isolated_git -C work branch side-branch
	(cd work && run_everref add side-branch --remote backup >/dev/null)
	isolated_git -C work tag scope-tag
	(cd work && run_everref run side-branch >/dev/null 2>&1)
	assert_equal "$(count_tag_events 'tags/scope-tag/created_*')" 0 "explicit-ref run stayed targeted"
	(cd work && run_everref run >/dev/null 2>&1)
	assert_equal "$(count_tag_events 'tags/scope-tag/created_*')" 1 "default run covers tags"
	record_backed_up_object "$(isolated_git -C work rev-parse scope-tag)"
	record_backed_up_object "$(branch_tip work side-branch)"
}

test_tags_off_stops_tag_processing() {
	(cd work && run_everref tags --remote backup off >/dev/null)
	assert_equal "$(isolated_git -C work config --get-all everref-remote.backup.tags | wc --lines)" 0 "tag config gone"
}

execute_test_cases \
	test_local_tags_are_backed_up_with_annotation_preserved \
	test_a_moved_tag_freezes_the_old_lineage_a_deleted_tag_gets_a_tombstone \
	test_bridged_tags_flow_through_the_mirror_namespace \
	test_restore_materialises_tags_and_never_overwrites_a_different_one \
	test_divergent_annotated_tags_across_backup_remotes_conflict \
	test_a_reserved_component_tag_name_warns_without_failing_the_run \
	test_a_targeted_run_skips_tag_sources_a_default_run_includes_them \
	test_tags_off_stops_tag_processing

verify_append_only_invariant
