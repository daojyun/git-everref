#!/usr/bin/env bash
# Integration tests: drive the real everref binary against real git
# repositories, end to end. Backup remotes are bare repositories on local
# paths, and a second bare repository serves as a bridge source, so no
# network is needed (design §11).
set -euo pipefail

EVERREF=${EVERREF:-$(pwd)/everref}
[ -x "$EVERREF" ] || { echo "everref binary not found at $EVERREF (run 'make build' first)" >&2; exit 1; }

WORKDIR=$(mktemp -d)
trap 'rm -rf "$WORKDIR"' EXIT
cd "$WORKDIR"

# Timer units land in an isolated XDG tree; systemctl calls are skipped so
# the suite runs without a systemd user session (unit files are asserted
# directly, per design §11).
export XDG_CONFIG_HOME="$WORKDIR/xdg"
export EVERREF_NO_SYSTEMCTL=1
UNITDIR="$XDG_CONFIG_HOME/systemd/user"

# Every oid ever recorded on the backup is appended here; the final check
# asserts each one is still reachable — the core guarantee (design §4).
RECORDED_OIDS="$WORKDIR/recorded-oids"
: > "$RECORDED_OIDS"

FAILURES=0
CURRENT=""

t() { CURRENT="$1"; echo "--- $1"; }
fail() { echo "FAIL($CURRENT): $*" >&2; FAILURES=$((FAILURES + 1)); }

assert_eq() { # actual expected label
  [ "$1" = "$2" ] || fail "$3: got '$1', want '$2'"
}
assert_contains() { # haystack needle label
  case "$1" in *"$2"*) ;; *) fail "$3: '$2' not found in output:
$1";; esac
}

git_test() { # a git that never inherits user or system config
  GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null git "$@"
}
ev() {
  GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null "$EVERREF" "$@"
}

new_repo() { # dir
  git_test init -q -b main "$1"
  git_test -C "$1" config user.name tester
  git_test -C "$1" config user.email tester@invalid
}
commit() { # repo message
  echo "$2 $RANDOM" >> "$1/file.txt"
  git_test -C "$1" add file.txt
  git_test -C "$1" commit -q -m "$2"
}
tip() { git_test -C "$1" rev-parse "refs/heads/${2:-main}"; }
backup_ref() { # event-ref -> oid on the backup, empty if absent
  git_test -C backup.git rev-parse --verify --quiet "$1" 2>/dev/null || true
}
record() { echo "$1" >> "$RECORDED_OIDS"; }
count_events() { # dir-prefix
  git_test -C backup.git for-each-ref "$1" --format='%(refname)' | wc -l
}
journal_len() { # canonical
  local head
  head=$(backup_ref "refs/heads/everref/journal/$1/journal")
  [ -n "$head" ] && git_test -C backup.git rev-list --count "$head" || echo 0
}

# ---------------------------------------------------------------- setup
git_test init -q --bare backup.git
new_repo work
git_test -C work remote add backup ../backup.git
commit work c1

# ---------------------------------------------------------------- add
t "add protects the current branch"
out=$(cd work && ev add --remote backup)
assert_contains "$out" "protecting main -> backup" "add output"
assert_eq "$(git_test -C work config --get everref.heads/main.remote)" "backup" "config written"

t "add refuses unknown remotes, missing branches, reserved names"
(cd work && ev add --remote nosuch) 2>/dev/null && fail "unknown remote accepted" || assert_eq "$?" 2 "unknown remote exit code"
(cd work && ev add nosuchbranch --remote backup) 2>/dev/null && fail "missing branch accepted" || assert_eq "$?" 2 "missing branch exit code"
git_test -C work branch tools/journal
(cd work && ev add tools/journal --remote backup) 2>/dev/null && fail "reserved name accepted" || assert_eq "$?" 2 "reserved name exit code"
git_test -C work branch -q -D tools/journal

t "usage errors exit 2"
set +e
(cd work && ev bogus >/dev/null 2>&1); c1=$?
(cd work && ev add main >/dev/null 2>&1); c2=$?
set -e
assert_eq "$c1" 2 "unknown command exit code"
assert_eq "$c2" 2 "missing required flag exit code"

t "an empty config value is a config error, not a runtime failure"
git_test -C work config --add everref.heads/ghost.remote ""
set +e
err=$(cd work && ev list 2>&1 >/dev/null); c=$?
set -e
assert_eq "$c" 2 "empty remote exit code"
assert_contains "$err" "empty remote" "empty remote message names the problem"
git_test -C work config --remove-section everref.heads/ghost

# ---------------------------------------------------------------- first run
t "first run creates a lineage and a journal"
out=$(cd work && ev run)
assert_contains "$out" "[new]" "first run reports new"
EV1=$(git_test -C backup.git for-each-ref 'refs/heads/everref/heads/main/*' --format='%(refname)')
assert_eq "$(echo "$EV1" | wc -l)" 1 "one event after first run"
case "$EV1" in */created_*) ;; *) fail "event is not a creation: $EV1";; esac
assert_eq "$(backup_ref "$EV1")" "$(tip work)" "lineage tip = source tip"
record "$(tip work)"
assert_eq "$(journal_len heads/main)" 1 "journal has one entry"

t "an idle run writes nothing"
out=$(cd work && ev run)
assert_contains "$out" "up to date" "idle run"
assert_eq "$(count_events 'refs/heads/everref/heads/main/')" 1 "still one event"
assert_eq "$(journal_len heads/main)" 1 "journal unchanged"

# ---------------------------------------------------------------- fast-forward
t "a new commit fast-forwards the active lineage"
commit work c2
out=$(cd work && ev run)
assert_contains "$out" "[fast-forward]" "ff reported"
assert_eq "$(count_events 'refs/heads/everref/heads/main/')" 1 "same event ref"
assert_eq "$(backup_ref "$EV1")" "$(tip work)" "lineage advanced"
record "$(tip work)"
assert_eq "$(journal_len heads/main)" 2 "journal appended"

# ---------------------------------------------------------------- divergence
t "a history rewrite starts a new lineage and freezes the old one"
OLD_TIP=$(tip work)
git_test -C work commit -q --amend -m "c2 rewritten"
out=$(cd work && ev run 2>&1)
assert_contains "$out" "new lineage" "divergence reported"
assert_contains "$out" "frozen" "freeze warned"
assert_eq "$(count_events 'refs/heads/everref/heads/main/')" 2 "two lineages"
assert_eq "$(backup_ref "$EV1")" "$OLD_TIP" "old lineage frozen at old tip"
record "$(tip work)"
assert_eq "$(journal_len heads/main)" 3 "journal appended"

# ---------------------------------------------------------------- regression
t "a backwards reset is journalled without touching event refs"
ACTIVE=$(git_test -C backup.git for-each-ref 'refs/heads/everref/heads/main/*' --format='%(refname)' | sort | tail -1)
ACTIVE_TIP=$(backup_ref "$ACTIVE")
commit work c3
(cd work && ev run >/dev/null)
record "$(tip work)"
git_test -C work reset -q --hard HEAD~1
out=$(cd work && ev run)
assert_contains "$out" "regressed" "regression reported"
assert_eq "$(count_events 'refs/heads/everref/heads/main/')" 2 "no new event for regression"
assert_eq "$(journal_len heads/main)" 5 "journal recorded the regression"
t "a repeated regression run is idempotent"
(cd work && ev run >/dev/null)
assert_eq "$(journal_len heads/main)" 5 "no duplicate regression entry"

# ---------------------------------------------------------------- deletion
t "deleting a protected branch records a tombstone"
git_test -C work branch feature
(cd work && ev add feature --remote backup && ev run feature >/dev/null)
record "$(tip work feature)"
FEATURE_TIP=$(tip work feature)
git_test -C work branch -D feature
out=$(cd work && ev run feature)
assert_contains "$out" "deleted" "deletion reported"
DEL=$(git_test -C backup.git for-each-ref 'refs/heads/everref/heads/feature/deleted_*' --format='%(refname)')
assert_eq "$(echo "$DEL" | wc -l)" 1 "one tombstone"
assert_eq "$(backup_ref "$DEL")" "$FEATURE_TIP" "tombstone pins last tip"
out=$(cd work && ev status feature)
assert_contains "$out" "DELETED (recorded as" "status distinguishes a recorded deletion"

t "recreating the branch starts a fresh lineage"
git_test -C work branch feature
(cd work && ev run feature >/dev/null)
record "$(tip work feature)"
assert_eq "$(count_events 'refs/heads/everref/heads/feature/created_*')" 2 "two creations for feature"

# ---------------------------------------------------------------- bridged refs
t "a bridged branch is fetched and backed up"
git_test init -q --bare src.git
new_repo srcwork
commit srcwork up1
git_test -C srcwork push -q ../src.git main
git_test -C work remote add origin ../src.git
(cd work && ev add origin/main --remote backup && ev run origin/main >/dev/null)
BR=$(git_test -C backup.git for-each-ref 'refs/heads/everref/remotes/origin/main/*' --format='%(refname)')
assert_eq "$(echo "$BR" | wc -l)" 1 "bridged lineage created"
assert_eq "$(backup_ref "$BR")" "$(tip srcwork)" "bridged tip backed up"
record "$(tip srcwork)"

t "upstream movement flows through the bridge"
commit srcwork up2
git_test -C srcwork push -q ../src.git main
(cd work && ev run origin/main >/dev/null)
assert_eq "$(backup_ref "$BR")" "$(tip srcwork)" "bridge fast-forwarded"
record "$(tip srcwork)"

t "an unreachable source is an error, never a deletion"
mv src.git src.git.away
set +e
(cd work && ev run origin/main >/dev/null 2>&1)
code=$?
set -e
assert_eq "$code" 1 "outage exit code"
assert_eq "$(count_events 'refs/heads/everref/remotes/origin/main/deleted_*')" 0 "no tombstone for an outage"
mv src.git.away src.git

t "a branch deleted on the source records a real deletion"
git_test -C src.git update-ref -d refs/heads/main
(cd work && ev run origin/main >/dev/null)
assert_eq "$(count_events 'refs/heads/everref/remotes/origin/main/deleted_*')" 1 "tombstone for real deletion"

t "hook triggers are rejected for bridged refs"
(cd work && ev add origin/main --remote backup --trigger post-commit) 2>/dev/null && fail "trigger accepted" || assert_eq "$?" 2 "trigger exit code"

# ---------------------------------------------------------------- concurrency
t "two clones backing up to the same remote never lose data"
git_test clone -q work clone2 2>/dev/null
git_test -C clone2 config user.name tester
git_test -C clone2 config user.email tester@invalid
git_test -C clone2 remote add backup ../backup.git
(cd clone2 && ev add main --remote backup)
commit clone2 divergent-in-clone2
commit work c4
# A genuine race: both clones decide and push at the same time. Losing a
# push must be re-decided from fresh remote state and still succeed.
(cd clone2 && ev run >/dev/null 2>&1) & pid1=$!
(cd work && ev run >/dev/null 2>&1) & pid2=$!
wait "$pid1" || fail "clone2's concurrent run failed"
wait "$pid2" || fail "work's concurrent run failed"
record "$(tip clone2)"
record "$(tip work)"
# Both tips must be recorded; git's non-fast-forward rejection plus
# re-decision means at worst an extra lineage, never loss (design §3).
# Settle: which lineage ended up active is racy, so re-run from work to
# make its tip the active lineage before the deterministic tests below.
(cd work && ev run >/dev/null 2>&1)
record "$(tip work)"

# ---------------------------------------------------------------- status/log/list
t "status, log, and list read back sensibly"
out=$(cd work && ev status --all 2>&1) || true
assert_contains "$out" "up to date" "status shows main"
out=$(cd work && ev log main)
assert_contains "$out" "created_" "log lists events"
out=$(cd work && ev list --porcelain)
assert_contains "$out" "heads/main	backup" "porcelain list"

t "dry-run writes nothing"
commit work c5
before=$(git_test -C backup.git for-each-ref | git_test hash-object --stdin)
out=$(cd work && ev run --dry-run)
assert_contains "$out" "would fast-forward" "dry-run reports"
after=$(git_test -C backup.git for-each-ref | git_test hash-object --stdin)
assert_eq "$after" "$before" "backup untouched by dry-run"
(cd work && ev run >/dev/null)
record "$(tip work)"

# ---------------------------------------------------------------- restore
t "restore recreates a deleted local branch at its active tip"
git_test -C work branch keepme
(cd work && ev add keepme --remote backup >/dev/null && ev run keepme >/dev/null)
KEEP_TIP=$(tip work keepme)
record "$KEEP_TIP"
git_test -C work branch -q -D keepme
(cd work && ev restore >/dev/null 2>&1)
assert_eq "$(tip work keepme)" "$KEEP_TIP" "keepme recreated"

t "restore never overwrites an existing ref"
commit work ahead-of-backup
AHEAD_TIP=$(tip work)
err=$(cd work && ev restore 2>&1 >/dev/null) || true
assert_contains "$err" "not overwritten" "diverged branch skipped with a warning"
assert_eq "$(tip work)" "$AHEAD_TIP" "local main untouched"
(cd work && ev run >/dev/null)
record "$(tip work)"

t "restore --at replays the journal in a fresh clone"
T1=$(date +%s)
TIP1=$(tip work)
sleep 1.2
commit work later-commit
(cd work && ev run >/dev/null)
TIP2=$(tip work)
record "$TIP2"
git_test clone -q backup.git restored-full 2>/dev/null
(cd restored-full && ev restore --remote origin >/dev/null 2>&1)
assert_eq "$(git_test -C restored-full rev-parse refs/heads/main)" "$TIP2" "full restore = current tip"
git_test clone -q backup.git restored-at 2>/dev/null
(cd restored-at && ev restore --remote origin --at "@$T1" >/dev/null 2>&1)
assert_eq "$(git_test -C restored-at rev-parse refs/heads/main)" "$TIP1" "--at restores the tip as of that time"

t "restore --include-deleted materialises a tombstoned ref"
git_test -C work branch doomed
(cd work && ev add doomed --remote backup >/dev/null && ev run doomed >/dev/null)
DOOM_TIP=$(tip work doomed)
record "$DOOM_TIP"
git_test -C work branch -q -D doomed
(cd work && ev run doomed >/dev/null)
git_test clone -q backup.git restored-del 2>/dev/null
(cd restored-del && ev restore --remote origin >/dev/null 2>&1)
if git_test -C restored-del rev-parse --verify --quiet refs/heads/doomed >/dev/null; then
  fail "deleted ref restored without --include-deleted"
fi
(cd restored-del && ev restore --remote origin --include-deleted >/dev/null 2>&1)
assert_eq "$(git_test -C restored-del rev-parse refs/heads/doomed)" "$DOOM_TIP" "tombstoned ref materialised at its last tip"

t "multi-remote restore merges a stale remote and reports the source"
git_test init -q --bare backup2.git
git_test -C work remote add backup2 ../backup2.git
(cd work && ev add main --remote backup2 >/dev/null && ev run >/dev/null)
commit work newer-only-on-first-backup
(cd work && ev rm main --remote backup2 >/dev/null && ev run >/dev/null && ev add main --remote backup2 >/dev/null)
record "$(tip work)"
git_test -C work branch -q -D keepme
set +e
out=$(cd work && ev restore --branches 2>&1)
c=$?
set -e
assert_eq "$c" 0 "multi-remote restore exit code (output: $out)"
assert_contains "$out" "from backup]" "fuller remote reported as the source"
assert_eq "$(tip work keepme)" "$KEEP_TIP" "restored despite one remote being stale"

t "conflicting remotes abort restore with exit 3, nothing written"
ORPHAN=$(git_test -C work commit-tree "$(git_test -C work mktree </dev/null)" -m orphan </dev/null)
FROZEN=$(git_test -C backup.git for-each-ref 'refs/heads/everref/heads/main/created_*' --format='%(refname)' | sort | head -1)
git_test -C work push -q ../backup2.git "$ORPHAN:$FROZEN"
git_test -C work branch -q -D keepme
set +e
(cd work && ev restore >/dev/null 2>&1); c=$?
set -e
assert_eq "$c" 3 "conflict exit code"
err=$(cd work && ev restore 2>&1 >/dev/null) || true
assert_contains "$err" "disagree" "conflict names the ref and remotes"
if git_test -C work rev-parse --verify --quiet refs/heads/keepme >/dev/null; then
  fail "conflict abort still wrote a ref"
fi
(cd work && ev restore --remote backup >/dev/null 2>&1) || fail "restore --remote should bypass the conflict"
assert_eq "$(tip work keepme)" "$KEEP_TIP" "single-remote restore succeeded"
(cd work && ev rm main --remote backup2 >/dev/null)
git_test -C work remote remove backup2

t "tombstones at different tips still merge (a remote missed a fast-forward)"
git_test init -q --bare backup3.git
git_test -C work remote add backup3 ../backup3.git
git_test -C work branch -q zombie main~1
(cd work && ev add zombie --remote backup --remote backup3 >/dev/null && ev run zombie >/dev/null)
(cd work && ev rm zombie --remote backup3 >/dev/null)   # simulate backup3 offline
git_test -C work branch -q -f zombie main               # fast-forward zombie
(cd work && ev run zombie >/dev/null)                   # only backup sees the new tip
(cd work && ev add zombie --remote backup3 >/dev/null)  # back online
git_test -C work branch -q -D zombie
(cd work && ev run zombie >/dev/null)                   # tombstones: backup@main, backup3@main~1
set +e
out=$(cd work && ev restore --branches 2>&1)
c=$?
set -e
assert_eq "$c" 0 "different-tip tombstones merge, no false conflict (output: $out)"

# ---------------------------------------------------------------- tags
tag_events() { # tag-canonical-dir pattern-suffix
  git_test -C backup.git for-each-ref "refs/tags/everref/$1" --format='%(refname)' | wc -l
}

t "local tags are backed up: annotated object preserved, lightweight too"
git_test -C work tag -a t-annot -m "annotated tag"
git_test -C work tag t-light
(cd work && ev tags --remote backup on >/dev/null)
(cd work && ev run >/dev/null 2>&1)
ANNOT_OID=$(git_test -C work rev-parse refs/tags/t-annot)  # the tag object
assert_eq "$(tag_events 'tags/t-annot/created_*')" 1 "annotated tag lineage"
assert_eq "$(git_test -C backup.git rev-parse "$(git_test -C backup.git for-each-ref 'refs/tags/everref/tags/t-annot/created_*' --format='%(refname)')")" "$ANNOT_OID" "tag object itself recorded"
assert_eq "$(tag_events 'tags/t-light/created_*')" 1 "lightweight tag lineage"
record "$(git_test -C work rev-parse refs/tags/t-annot^{commit})"

t "a moved tag freezes the old lineage; a deleted tag gets a tombstone"
git_test -C work tag -f t-light HEAD~1 >/dev/null 2>&1
(cd work && ev run >/dev/null 2>&1)
assert_eq "$(tag_events 'tags/t-light/created_*')" 2 "re-tag starts a new lineage"
git_test -C work tag -d t-annot >/dev/null
(cd work && ev run >/dev/null 2>&1)
assert_eq "$(tag_events 'tags/t-annot/deleted_*')" 1 "deleted tag tombstoned"

t "bridged tags flow through the mirror namespace, never local refs/tags"
git_test -C srcwork tag up-tag
git_test -C srcwork push -q ../src.git up-tag
git_test -C src.git update-ref refs/heads/main "$(git_test -C srcwork rev-parse main)" 2>/dev/null || true
(cd work && ev tags --remote backup on --source origin >/dev/null)
(cd work && ev run >/dev/null 2>&1)
assert_eq "$(tag_events 'remotes/origin/tags/up-tag/created_*')" 1 "bridged tag lineage"
if git_test -C work rev-parse --verify --quiet refs/tags/up-tag >/dev/null; then
  fail "bridged tag leaked into local refs/tags"
fi
record "$(git_test -C srcwork rev-parse up-tag^{commit} 2>/dev/null || git_test -C srcwork rev-parse up-tag)"

t "restore materialises tags and never overwrites a different one"
git_test clone -q backup.git restored-tags 2>/dev/null
(cd restored-tags && ev restore --remote origin --tags --include-deleted >/dev/null 2>&1)
assert_eq "$(git_test -C restored-tags rev-parse refs/tags/t-annot)" "$ANNOT_OID" "annotated tag restored intact"
git_test -C work tag t-conflict HEAD~1
(cd work && ev run >/dev/null 2>&1)
# Occupy the name locally with a guaranteed-different object (the annotated
# tag object itself, never equal to t-conflict's commit).
git_test -C restored-tags tag t-conflict refs/tags/t-annot
err=$(cd restored-tags && ev restore --remote origin --tags 2>&1 >/dev/null) || true
assert_contains "$err" "not overwritten" "existing different tag skipped with a warning"

t "divergent annotated tags across backup remotes conflict, never merge"
git_test init -q --bare backup-t2.git
git_test -C work remote add backup-t2 ../backup-t2.git
DIVERGE_C=$(git_test -C work rev-parse HEAD~2)
git_test -C work tag -a t-div -m "annotation one" "$DIVERGE_C"
(cd work && ev run >/dev/null 2>&1)                 # records object ONE on backup
OBJ1=$(git_test -C work rev-parse refs/tags/t-div)
git_test -C work tag -d t-div >/dev/null
git_test -C work tag -a t-div -m "annotation two" "$DIVERGE_C"
git_test -C work push -q ../backup-t2.git "refs/tags/t-div:refs/tags/everref/tags/t-div/created_9999999999"
git_test clone -q backup.git restored-div 2>/dev/null
git_test -C restored-div remote add b2 ../backup-t2.git
git_test -C restored-div config everref.heads/placeholder.remote origin
git_test -C restored-div config --add everref.heads/placeholder.remote b2
set +e
(cd restored-div && ev restore --tags >/dev/null 2>&1); c=$?
set -e
assert_eq "$c" 3 "different tag objects at one commit must conflict"
git_test -C work tag -d t-div >/dev/null
(cd work && ev run >/dev/null 2>&1)
git_test -C work remote remove backup-t2

t "a reserved-component tag name warns without failing the run"
git_test -C work tag tools/journal
set +e
err=$(cd work && ev run 2>&1 >/dev/null); c=$?
set -e
assert_eq "$c" 0 "reserved tag name must not fail the run"
assert_contains "$err" "reserved component" "reserved tag warned about"
git_test -C work tag -d tools/journal >/dev/null

t "a targeted run skips tag sources; a default run includes them"
git_test -C work tag t-scope
(cd work && ev run feature >/dev/null 2>&1)
assert_eq "$(tag_events 'tags/t-scope/created_*')" 0 "explicit-ref run stayed targeted"
(cd work && ev run >/dev/null 2>&1)
assert_eq "$(tag_events 'tags/t-scope/created_*')" 1 "default run covers tags"
record "$(git_test -C work rev-parse t-scope^{commit} 2>/dev/null || git_test -C work rev-parse t-scope)"

t "tags off stops tag processing"
(cd work && ev tags --remote backup off >/dev/null)
assert_eq "$(git_test -C work config --get-all everref-remote.backup.tags | wc -l)" 0 "tag config gone"

t "expire deletes only fully-backed-up local branches"
git_test -C work branch expendable
(cd work && ev add expendable --remote backup >/dev/null && ev run expendable >/dev/null)
EXP_TIP=$(tip work expendable)
record "$EXP_TIP"
(cd work && ev expire expendable >/dev/null)
if git_test -C work rev-parse --verify --quiet refs/heads/expendable >/dev/null; then
  fail "expire did not delete the backed-up branch"
fi
git_test -C work branch not-backed
(cd work && ev add not-backed --remote backup >/dev/null)
git_test -C work commit -q --allow-empty -m bump
git_test -C work branch -q -f not-backed HEAD
set +e
(cd work && ev expire not-backed >/dev/null 2>&1); c=$?
set -e
assert_eq "$c" 1 "expire refuses a branch whose tip is not recorded"
git_test -C work rev-parse --verify --quiet refs/heads/not-backed >/dev/null || fail "refused branch was deleted anyway"
git_test -C work branch -q -D not-backed
(cd work && ev rm not-backed >/dev/null 2>&1) || true

t "expire --before prunes mirror refs and old logs"
mkdir -p "$WORKDIR/work/.git/everref/logs"
touch -d '400 days ago' "$WORKDIR/work/.git/everref/logs/run-old.log"
touch "$WORKDIR/work/.git/everref/logs/run-new.log"
(cd work && ev expire --before '1 year ago' >/dev/null)
[ -f "$WORKDIR/work/.git/everref/logs/run-old.log" ] && fail "old log not pruned"
[ -f "$WORKDIR/work/.git/everref/logs/run-new.log" ] || fail "recent log pruned"
assert_eq "$(git_test -C work for-each-ref 'refs/everref/mirror' --format='%(refname)' | wc -l)" 0 "mirror refs pruned"

t "shell completion generates"
ev completion bash >/dev/null || fail "bash completion failed"

# ---------------------------------------------------------------- triggers
active_ref() { # branch -> newest created_ event ref on the backup
  git_test -C backup.git for-each-ref "refs/heads/everref/heads/$1/*" --format='%(refname)' | grep '/created_' | sort -t_ -k2 -n | tail -1
}
wait_backup_tip() { # branch tip — poll for a detached run to land
  for _ in $(seq 1 150); do
    [ "$(backup_ref "$(active_ref "$1")")" = "$2" ] && return 0
    sleep 0.1
  done
  return 1
}

t "post-commit trigger installs a hook and backs up automatically"
(cd work && ev add main --remote backup --trigger post-commit >/dev/null)
HOOK="$WORKDIR/work/.git/hooks/post-commit"
[ -x "$HOOK" ] || fail "post-commit hook not installed or not executable"
grep -q "everref managed block" "$HOOK" || fail "hook lacks the managed block"
commit work auto-commit-1
wait_backup_tip main "$(tip work)" || fail "hook-triggered detached backup never arrived"
record "$(tip work)"

t "pre-push trigger preserves an existing hook and fires for pushed branches"
cat > "$WORKDIR/work/.git/hooks/pre-push" <<'HOOKEOF'
#!/bin/sh
touch .git/custom-prepush-ran
HOOKEOF
chmod +x "$WORKDIR/work/.git/hooks/pre-push"
(cd work && ev add feature --remote backup --trigger pre-push >/dev/null)
grep -q "custom-prepush-ran" "$WORKDIR/work/.git/hooks/pre-push" || fail "custom hook content lost"
grep -q "everref managed block" "$WORKDIR/work/.git/hooks/pre-push" || fail "block not appended"
git_test -C work branch -q -f feature main
git_test init -q --bare publish.git
git_test -C work push -q ../publish.git feature
[ -f "$WORKDIR/work/.git/custom-prepush-ran" ] || fail "custom hook part did not run"
wait_backup_tip feature "$(tip work feature)" || fail "pre-push detached backup never arrived"
record "$(tip work feature)"

t "removing the last trigger removes the block, keeps custom content"
(cd work && ev rm feature --trigger pre-push >/dev/null)
grep -q "everref managed block" "$WORKDIR/work/.git/hooks/pre-push" && fail "pre-push block not removed"
grep -q "custom-prepush-ran" "$WORKDIR/work/.git/hooks/pre-push" || fail "custom pre-push content lost"
(cd work && ev rm main --trigger post-commit >/dev/null)
if [ -f "$WORKDIR/work/.git/hooks/post-commit" ]; then
  fail "everref-only post-commit hook file not deleted"
fi

t "a schedule materialises as a systemd unit pair"
(cd work && ev add main --remote backup --schedule hourly >/dev/null)
assert_eq "$(ls "$UNITDIR" | grep -c '\.timer$')" 1 "one timer unit"
TIMER=$(ls "$UNITDIR"/everref-*.timer)
grep -q 'OnCalendar=hourly' "$TIMER" || fail "timer lacks the cadence"
grep -q 'Persistent=true' "$TIMER" || fail "timer not persistent"
SERVICE="${TIMER%.timer}.service"
grep -q 'run --schedule' "$SERVICE" || fail "service does not invoke run --schedule"
grep -q "$WORKDIR/work" "$SERVICE" || fail "service lacks the repository path"

t "changing the cadence replaces the unit pair"
(cd work && ev add main --remote backup --schedule daily >/dev/null)
assert_eq "$(ls "$UNITDIR" | grep -c '\.timer$')" 1 "still exactly one timer"
grep -q 'OnCalendar=daily' "$UNITDIR"/everref-*.timer || fail "cadence not updated"

t "run --schedule backs up exactly the matching branches"
commit work sched-commit
(cd work && ev run --schedule daily >/dev/null)
assert_eq "$(backup_ref "$(active_ref main)")" "$(tip work)" "scheduled run backed main up"
record "$(tip work)"
(cd work && ev run --schedule hourly >/dev/null 2>&1) || fail "a dropped cadence firing must exit 0"

t "reconciliation heals drift from a read-only command"
rm -f "$UNITDIR"/everref-*
(cd work && ev list >/dev/null 2>&1)
assert_eq "$(ls "$UNITDIR" | grep -c '\.timer$')" 1 "unit regenerated by 'list'"

t "a timer firing for a deleted repository removes its own units"
new_repo tmprepo
git_test -C tmprepo remote add backup ../backup.git
commit tmprepo t1
(cd tmprepo && ev add --remote backup --schedule hourly >/dev/null)
assert_eq "$(ls "$UNITDIR" | grep -c '\.timer$')" 2 "second repository's timer present"
rm -rf tmprepo
ev -C "$WORKDIR/tmprepo" run --schedule hourly >/dev/null 2>&1 || fail "orphan firing must exit 0"
assert_eq "$(ls "$UNITDIR" | grep -c '\.timer$')" 1 "orphaned unit removed itself"

t "a failed background run is surfaced and cleared"
echo boom > "$WORKDIR/work/.git/everref/last-run.log"
err=$(cd work && ev list 2>&1 >/dev/null)
assert_contains "$err" "background backup failed" "stale failure surfaced on a foreground command"
(cd work && ev run >/dev/null 2>&1)
if [ -f "$WORKDIR/work/.git/everref/last-run.log" ]; then
  fail "failure marker not cleared by a successful run"
fi

t "a broken hook degrades read-only commands to a warning; mutating ones insist"
(cd work && ev add main --remote backup --trigger post-commit >/dev/null)
printf '#!/usr/bin/env python3\nprint("not shell")\n' > "$WORKDIR/work/.git/hooks/post-commit"
set +e
err=$(cd work && ev list 2>&1 >/dev/null); c=$?
set -e
assert_eq "$c" 0 "list survives a hook needing manual attention"
assert_contains "$err" "reconciliation postponed" "list warns instead of aborting"
(cd work && ev status >/dev/null 2>&1) || fail "status must survive a broken hook"
set +e
(cd work && ev run >/dev/null 2>&1); c=$?
set -e
assert_eq "$c" 1 "a mutating command still insists on reconciliation"
rm -f "$WORKDIR/work/.git/hooks/post-commit"

t "a moved repository retires its old units on the next command"
new_repo moveme
git_test -C moveme remote add backup ../backup.git
commit moveme m1
(cd moveme && ev add --remote backup --schedule weekly >/dev/null)
BEFORE=$(ls "$UNITDIR" | grep -c '\.timer$')
mv moveme moved-here
(cd moved-here && ev list >/dev/null 2>&1)
assert_eq "$(ls "$UNITDIR" | grep -c '\.timer$')" "$BEFORE" "moved repo: same timer count, no orphan pair"
grep -q "moved-here" "$UNITDIR"/everref-*.timer || fail "regenerated unit lacks the new path"
if grep -rq "$WORKDIR/moveme" "$UNITDIR" 2>/dev/null; then
  fail "a unit still points at the pre-move path"
fi
(cd moved-here && ev reset >/dev/null 2>&1)

t "reset removes hooks, timers, and config together"
(cd work && ev add main --remote backup --trigger post-commit >/dev/null)
(cd work && ev reset >/dev/null)
assert_eq "$(git_test -C work config --get-regexp '^everref' | wc -l)" 0 "work config gone"
if [ -f "$WORKDIR/work/.git/hooks/post-commit" ]; then
  fail "post-commit hook survived reset"
fi
grep -q "everref managed block" "$WORKDIR/work/.git/hooks/pre-push" && fail "pre-push block survived reset"
assert_eq "$(ls "$UNITDIR" | grep -c '\.timer$')" 0 "timer units survived reset"

# ---------------------------------------------------------------- reset
t "reset removes all config and nothing else"
(cd clone2 && ev reset >/dev/null)
assert_eq "$(git_test -C clone2 config --get-regexp '^everref' | wc -l)" 0 "config gone"
assert_eq "$(git_test -C clone2 status --porcelain | wc -l)" 0 "working tree untouched"

# ---------------------------------------------------------------- the invariant
t "every oid ever recorded stays reachable on the backup"
git_test -C backup.git rev-list --all > all-reachable
while read -r oid; do
  grep -q "$oid" all-reachable || fail "recorded commit $oid is no longer reachable"
done < "$RECORDED_OIDS"
git_test -C backup.git fsck --full --strict >/dev/null 2>&1 || fail "backup fsck failed"

echo
if [ "$FAILURES" -gt 0 ]; then
  echo "INTEGRATION: $FAILURES failure(s)" >&2
  exit 1
fi
echo "INTEGRATION: all tests passed"
