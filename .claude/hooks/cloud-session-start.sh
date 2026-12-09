#!/bin/bash
# SessionStart hook for Claude Code cloud sessions (claude.ai/code).
#
# A cloud session starts from a fresh clone on a new VM, so there is no
# ./barrys yet. This builds it before the first prompt and tells the session
# what it found: whether the login is set, whether Barry's can be reached, and
# the person's preferences. Anywhere else (CLAUDE_CODE_REMOTE unset) it does
# nothing.
#
# It reads the environment's variables: BARRYS_EMAIL and BARRYS_PASSWORD, and
# BARRYS_PREFS when the preferences are kept there.
#
# Whatever this prints goes into the session's context, so it says only
# whether the login is set and never what it is. It always exits 0: a failed
# build is reported to the session, not allowed to stop it from starting.

[ "$CLAUDE_CODE_REMOTE" = "true" ] || exit 0

cd "${CLAUDE_PROJECT_DIR:-.}" || exit 0

if out=$(go build -o barrys . 2>&1); then
  echo "Cloud session: built ./barrys with $(go env GOVERSION)."
else
  echo "Cloud session: building ./barrys failed. Output of 'go build -o barrys .':"
  echo "$out"
  exit 0
fi

if [ -n "$BARRYS_EMAIL" ] && [ -n "$BARRYS_PASSWORD" ]; then
  echo "BARRYS_EMAIL and BARRYS_PASSWORD are set."
else
  echo "BARRYS_EMAIL or BARRYS_PASSWORD is not set, so only the public schedule works. They belong in the cloud environment's settings, not in the conversation."
fi

# The studio list is public, so this tells a blocked network from a bad login.
if out=$(timeout 30 ./barrys -list-locations 2>&1 >/dev/null); then
  reachable=yes
  echo "Barry's API answers from here."
else
  reachable=no
  echo "Barry's API does not answer from here: ${out:-no answer in 30 seconds}"
  echo "In a cloud environment that usually means barrysbootcamp.marianatek.com is missing from the environment's allowed domains."
fi

# Preferences come from preferences.json, or from BARRYS_PREFS in the
# environment's variables, which is how they last from one session to the next
# without being committed. They hold no login, so they are printed.
echo
if [ -s preferences.json ] || [ -n "$BARRYS_PREFS" ]; then
  echo "The person's preferences:"
  if [ "$reachable" = yes ]; then
    ./barrys prefs -check 2>&1
  else
    ./barrys prefs 2>&1
  fi
else
  ./barrys prefs 2>&1
  echo "Before anything else, offer to set preferences up: follow .claude/skills/preferences/SKILL.md."
fi

exit 0
