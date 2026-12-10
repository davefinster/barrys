---
name: preferences
description: Set up, show, change or save the person's Barry's preferences - their home studio, other studios, where in the room they like to start, and their usual times, instructors and classes. Use it in a first session, whenever the session has no preferences or they fail to load, and when the person asks to change a preference or says something that is one.
---

# Setting up preferences

The preferences record what this person usually wants, so that no session has
to ask again. `./barrys` reads them for two things: the home studio, and the
order in which to try spots. You read the rest. They hold no login and must
never get one.

They are one small JSON document, and it can be in two places:

- **`preferences.json`**, at the top of the repository. This is where you
  write it.
- **`BARRYS_PREFS`**, in the environment's variables: the same document
  encoded onto one line. This is how it lasts from one cloud session to the
  next, since each session starts on a new machine.

The file wins when both exist. `./barrys prefs` says which one is in use.

## When

- The session-start report, or `./barrys prefs`, says there are no
  preferences.
- A command fails with an error that names `preferences.json` or
  `$BARRYS_PREFS`.
- The person asks to see or change a preference, or says something that is
  one: "I've moved to the Venice studio", "I always start on the floor".

Offer it; do not insist. If they opened with a request ("book me the 6:10
tomorrow"), do that first. Ask only for what that request needs, such as which
studio, and afterwards offer to save what they told you. If they want no
preferences at all, carry on without any: pass `-location` yourself, and
ask about the spot each time.

## How to ask

- One question at a time, short, with the choices in the question. People are
  often on a phone. If you have a tool for asking multiple-choice questions,
  use it.
- Every choice you offer comes from a command you ran in this session. Studio
  IDs, studio names, timezones, spot names and the names of spot types differ
  between studios and change over time, so none of them come from memory.
  None come from `preferences.example.json` either: its values are an
  example, not a default.
- Any question can be skipped. Leave out what they skip. Every field is
  optional.
- Ask for nothing the file does not hold. No email, password, payment or
  health details go in it. If they volunteer one, leave it out and say so.

## The questions

### 1. Home studio

The studio they go to most.

1. If the login is set, run `./barrys reservations` first. If their upcoming
   bookings are all at one studio, offer it as the guess.
2. Otherwise ask which city or studio. Run `./barrys -list-locations` and
   find it by NAME, CITY and REGION. A city often has several studios; list
   them and let the person choose.
3. Take the row's LOCATION ID, NAME and TIMEZONE exactly as printed. A
   timezone such as `US/Pacific` looks old-fashioned and is right.

### 2. Other studios

Ask whether there are others they go to: near work, or in a city they travel
to. Same lookup, same three values for each. "None" is a fine answer.

### 3. Where they like to start

The spot someone books is where in the room they start the class: at most
studios a treadmill or a place on the floor. Rooms differ, so look at theirs
before asking.

1. With the login set, list a few days at the home studio with
   `./barrys -location <id> -days 3` (the file does not exist yet, so pass
   the ID). Pick a class of the kind they take and run
   `./barrys spots -class <id>`. It prints each spot type with its free and
   taken spots:

   ```
   Treadmill — 9/24 free
     free:  T-3 T-7 T-12 …
   Floor — 11/23 free
     free:  F-2 F-5 …
   ```

2. Ask which type they like to start on. Then ask whether any particular
   spots are favourites.
3. Build the `start` list, most wanted first: favourite spots by name, then
   types by the name `spots` printed before the dash. Upper and lower case do
   not matter.

How the list is used, which they should hear in a sentence: `book` and
`change-spot` take the first entry that has a free spot, and a type means its
lowest-numbered free spot. When nothing on the list is free, they take the
first free spot in the room and say so. A dry run shows the choice before
anything is booked, and `-spot` overrides the list for one booking.

- An entry that matches nothing in a room is skipped. So one list serves all
  their studios, as long as it ends with types.
- If they would rather choose each time, leave `start` out and say so in
  `notes`.
- Without the login there is no spot map to look at. Ask in plain words, keep
  the answer as a note ("Prefers to start on a treadmill"), and fill in
  `start` in a later session once the login is set.

### 4. Their usual pattern

These go in `notes`. Each note is one short sentence that a later session can
act on without having seen this conversation. Two or three questions are
enough; then ask "anything else?" and stop.

- The days and times they usually go, and any hard limit ("out by 7:30").
- Instructors they look for or avoid, with the names as the schedule prints
  them.
- The kinds of class they want or skip. Use the class names from the schedule
  you listed, not your own idea of what Barry's offers.
- What to do when a class is full: offer the waitlist, or only say it is
  full. Joining a waitlist (`-type waitlist`) has never been tested against a
  full class. Tell them that if they want it.
- How far ahead they like to book. `book -dry-run` reports when booking opens
  for a class.

## Write, check, show

1. Write `preferences.json` at the top of the repository:

   ```json
   {
     "home_studio": {"id": "9595", "name": "West Hollywood", "timezone": "US/Pacific"},
     "other_studios": [
       {"id": "9668", "name": "Santa Monica", "timezone": "US/Pacific"}
     ],
     "start": ["T-12", "T-14", "Treadmill", "Floor"],
     "notes": [
       "Usually goes on weekday mornings, and needs to be out by 7:30.",
       "Ask before putting them on a waitlist."
     ]
   }
   ```

   Those are the only four fields. A field the program does not know is an
   error. It stops every command except `prefs` and `-list-locations` until
   the file is fixed.

2. Run `./barrys prefs -check`. It prints the file as the program understands
   it and compares each studio with Barry's own list. Fix what it reports and
   run it again, until it says every studio matches.
3. Tell the person what it printed, in plain words, and ask whether it is
   right.

## Save it

A cloud session's machine is thrown away afterwards, and `preferences.json`
goes with it. Git ignores the file, so it is not committed by accident. To
last, the preferences go into the environment's variables, beside the login.
Nothing goes into the repository.

1. Run `./barrys prefs -env`. It prints one line that starts `BARRYS_PREFS=`.
2. Give the person that line in a code block of its own, whole and unchanged,
   so they can copy it. Do not shorten it or break it across lines.
3. Tell them where it goes. At claude.ai/code: open the environment selector
   under the message box, choose the settings icon beside their environment,
   then **Environment variables**. The line goes on a line of its own, like
   `BARRYS_EMAIL`, replacing any `BARRYS_PREFS` line already there. Then
   **Save changes**. From inside this session, the **⋯** menu beside the
   session's title has **Edit environment**. Those are the steps on the web.
   If they are in the phone app and cannot find them, claude.ai/code in a
   browser has them.
4. Say what to expect. Sessions started after that begin with these
   preferences. This session already has them, from the file.
5. Say what the line is, if they ask or seem wary of pasting it: their
   preferences and nothing else, encoded so that the quotes and spaces in
   them survive being pasted. It is not encrypted, and it holds no login.
   Anyone who can use the environment can read it, as with the other
   variables.

If they would rather not save them at all, the file still works for the rest
of this session. Leave it at that: do not edit `.gitignore` or anything else.

**Keeping them in the repository instead.** Some people would rather have
the file in a repository of their own. Do this only if they ask for it. It
is possible only when the session runs on a repository they can push to.
Most sessions run on the public repository itself, which nobody's session
can push to: say so, and point them to `README.md`, "A copy of your own".
In a copy, say first who can read the file there: anyone who can see the
repository, which is everyone if it is public. Then
`git add -f preferences.json` (the `-f` is needed because git ignores the
file), commit that file alone, and push the session's branch. It has to
reach the default branch before a new session sees it: **Create PR** on the
session's changes, then merge it on GitHub. Merging is theirs to do unless
they ask you to.

## Changing one later

Do not ask everything again.

1. If `./barrys prefs` says the preferences come from `$BARRYS_PREFS`, there
   is no file yet. Write them out first:
   `./barrys prefs -json > preferences.json`.
2. Change the one field in `preferences.json`.
3. Run `./barrys prefs -check` and tell them the result. It will say that
   `$BARRYS_PREFS` is set as well and not used: the file wins for the rest of
   this session, which is what you want.
4. Save it as above. The new line replaces the old one in the environment's
   variables. Until they do that, a new session starts with the old
   preferences.

## When they fail to load

The error says where the trouble is.

- **`preferences.json: …`** Fix the file and run `./barrys prefs -check`.
- **`$BARRYS_PREFS: …`** The line in the environment's variables was cut
  short or changed on its way in. You cannot repair the variable from here.
  Tell the person, and carry on in this session by writing
  `preferences.json`, which wins over the variable: ask them the questions
  again, or work from what they tell you. Then give them a fresh line from
  `./barrys prefs -env` to replace the bad one.

## The fields

| Field | What it is | Who uses it |
|---|---|---|
| `home_studio` | `id`, `name` and `timezone` of the studio they go to most | `./barrys`: the studio when `-location` is not given, and what "today" means |
| `other_studios` | The same three values for each other studio they go to | You: pass `-location <id>` when they name one |
| `start` | Spot names and spot types, most wanted first | `./barrys book` and `change-spot`, when `-spot` is not given |
| `notes` | Short sentences about their usual pattern | You: read them before suggesting a class |

Nothing in the preferences is permission to book. `CLAUDE.md`'s rule holds
whatever the notes say: show the dry run, and get a yes in the conversation.
