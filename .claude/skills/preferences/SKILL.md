---
name: preferences
description: Set up, show or change the person's Barry's preferences in preferences.json - their home studio, other studios, where in the room they like to start, and their usual times, instructors and classes. Use it in a first session, whenever preferences.json is missing or fails to load, and when the person asks to change a preference or says something that is one.
---

# Setting up preferences

`preferences.json`, at the top of the repository, records what this person
usually wants, so that no session has to ask again. `./barrys` reads it for
two things: the home studio, and the order in which to try spots. You read the
rest. It holds no login and must never get one.

## When

- The session-start report, or `./barrys prefs`, says there is no
  `preferences.json`.
- A command fails with an error that names `preferences.json`.
- The person asks to see or change a preference, or says something that is
  one: "I've moved to the Venice studio", "I always start on the floor".

Offer it; do not insist. If they opened with a request ("book me the 6:10
tomorrow"), do that first. Ask only for what that request needs, such as which
studio, and afterwards offer to save what they told you. If they want no
preferences at all, carry on without the file: pass `-location` yourself, and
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

A cloud session starts from a fresh copy of the repository's default branch.
The file lasts only if it gets there.

1. Ask whether to save the preferences to their repository, so that later
   sessions start with them. Say who will be able to read the file: anyone
   who can see the repository, which is everyone if it is public.
2. On a yes, commit `preferences.json`, and only that file, and push the
   session's branch.
3. The commit then has to reach the default branch. Say how: in a cloud
   session, **Create PR** on the session's changes, then merge that pull
   request on GitHub. If you have a tool that opens pull requests, open it
   and give them the link. Merging is theirs to do unless they ask you to.
   Say plainly that a new session starts without the preferences until it is
   merged.
4. If they would rather not save it, the file still works for the rest of
   this session.

A push that is refused usually means the session is running on a repository
that is not theirs. Preferences cannot be saved there. `README.md`, "Get your
own copy", is what they need.

## Changing one later

Change the one field, run `./barrys prefs -check`, tell them the result, and
save it the same way. Do not ask everything again.

## The fields

| Field | What it is | Who uses it |
|---|---|---|
| `home_studio` | `id`, `name` and `timezone` of the studio they go to most | `./barrys`: the studio when `-location` is not given, and what "today" means |
| `other_studios` | The same three values for each other studio they go to | You: pass `-location <id>` when they name one |
| `start` | Spot names and spot types, most wanted first | `./barrys book` and `change-spot`, when `-spot` is not given |
| `notes` | Short sentences about their usual pattern | You: read them before suggesting a class |

Nothing in the file is permission to book. `CLAUDE.md`'s rule holds whatever
the notes say: show the dry run, and get a yes in the conversation.
