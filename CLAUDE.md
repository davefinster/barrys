# barrys

An unofficial Go CLI for Barry's: the class schedule, spot availability,
booking, moving and cancelling, through the Mariana Tek API behind barrys.com.
`README.md` is the reference for the commands, the login, the preferences and
what has been learned about the API.

A session here is one of two kinds, and the request says which:

- **Using the CLI.** Someone asks what classes are on or what they have
  booked, or wants a class booked, moved or cancelled. This is most sessions,
  usually a Claude Code cloud session and often from a phone. Follow "Booking
  sessions" and leave the code alone: no edits, commits or pull requests. The
  one file you may write is `preferences.json`, and it is committed only if
  the person asks for that.
- **Changing the code.** Follow "Development".

## Booking sessions

A booking spends the person's real membership uses and class credits, and a
late cancel can cost a fee. A cloud session does not stop to ask before each
command, so the rules here are the only check there is.

### Setup

The CLI is `./barrys`. In a cloud session a SessionStart hook
(`.claude/hooks/cloud-session-start.sh`) builds it and reports three things:
whether the login is set, whether Barry's API answers, and the person's
preferences. If the binary is missing, build it with `go build -o barrys .`.

The login is `BARRYS_EMAIL` and `BARRYS_PASSWORD` in the environment, and the
CLI reads them by itself. Never print them, never dump the environment
(`env`, `printenv`, `set`), never pass them as flags, and never show
`~/.config/barrys/token.json`. If they are missing, say so and stop: they
belong in the cloud environment's settings, not in the conversation. If the
person pastes a password into the conversation, do not use it. Tell them to
put it in the environment's settings and to change it.

If the report says Barry's API does not answer, the environment's network
settings are the likely cause. `README.md`, "Create an environment", has the
one domain that has to be allowed.

Use `./barrys` for everything, even when other tools for Barry's are
available. The point of this setup is that the login goes from this session
straight to Barry's and nowhere else.

### Preferences

The preferences are what the person usually wants. They come from
`preferences.json`, or, when there is no file, from `BARRYS_PREFS` in the
environment, which is how they last from one cloud session to the next
without being committed. `./barrys prefs` prints them as the CLI understands
them and says which of the two they came from.

- **None yet:** offer to set them up, following
  `.claude/skills/preferences/SKILL.md`. The same goes when they ask to change
  a preference, or tell you something that is one. That file also says how to
  save them: `./barrys prefs -env` prints one line for the person to add to
  the environment's variables.
- **`home_studio`** is the studio of any command you do not give `-location`.
  When they name another studio, find it under `other_studios`, or with
  `./barrys -list-locations`, and pass its ID.
- **`start`** is the order in which `book` and `change-spot` try spots when
  you give no `-spot`. The dry run prints the spot it chose and why. Pass
  `-spot` only when the person asks for a spot in this conversation.
- **`notes`** are for you. Read them before you suggest a class: their usual
  times, the instructors and classes they like.

Preferences decide what to suggest and what to try first. They are never a
yes. Whatever they say, a booking, a move or a cancel waits for the person to
agree to it in this conversation.

Without preferences nothing is assumed. If the person has not said which
studio, ask.

### Reading: run these freely

```
./barrys -date 2026-12-09 -days 3   schedule, with class IDs, at the home studio
./barrys -location 9595,9668        other studios; -region <id> is every studio in a region
./barrys -list-locations            every studio, with location and region IDs and timezones
./barrys reservations               upcoming reservations, with reservation IDs
./barrys credits                    memberships and class credits
./barrys spots -class <id>          the spot map of one class
./barrys buy                        packages and memberships for sale
./barrys recommend                  the cheapest plan for the account's attendance
./barrys prefs                      the preferences as understood; -check compares their studios with Barry's
```

Dates are `YYYY-MM-DD` in the studio's local time. "Today" is the home
studio's today, or `TZ`'s when that is set; `./barrys prefs` says which. All
but `-list-locations` take `-json` when the table is not enough.

### Booking, moving, cancelling: dry run, show, then ask

1. Find the class in the schedule and make sure it is the one meant: studio,
   date, time, class name, instructor.
2. Run `./barrys book -class <id> -dry-run`, with `-spot <name>` if they asked
   for a spot. It validates everything and books nothing.
3. Show what it said: the class, the payment it would use, the spot.
4. Book for real, with the same command minus `-dry-run`, only after the
   person says yes to that class in this conversation. A yes to one class is
   not a yes to another, and a request to "see what's available" is not a yes
   to anything.
5. Run `./barrys reservations` and report the reservation: class, time, spot
   and reservation ID.

The same pattern holds for the other two writes:

- **Moving a spot:** `./barrys change-spot -reservation <id> -spot <name>
  -dry-run`, show the move, then run it for real after a yes.
- **Cancelling:** `cancel` ignores `-dry-run`, and a cancel that costs
  nothing goes through at once. So name the reservation (class, time, ID) and
  get a yes before `./barrys cancel -reservation <id>`. It refuses a cancel
  that would cost a usage, a credit or a fee. Show that message, and add
  `-force` only if the person, having seen it, says to cancel anyway.

When a dry run says the booking window has not opened, report when it opens.
Do not send a real booking to find out. `-type standby` and `-type waitlist`
are implemented but have never been tested against a full class; say so
before using either.

If a command fails, show its error as printed and stop. Do not retry a write.

## Development

```
go build -o barrys .
gofmt -l . && go vet ./... && go test ./...   what CI runs
./barrys probe                                live check of every read-only and dry-run path; needs the login
```

- The tests run against a fake of the API and need no login. The probe is the
  check against the real one, because unit tests can pass while the API
  drifts. It must never create, change or cancel a reservation.
- Do not run `book`, `change-spot` or `cancel` for real against an account to
  test a change. Use `-dry-run`, and ask the account's owner when only a real
  write would answer the question.
- The program has no dependencies outside the standard library, which is why
  it builds in a cloud session with no downloads. Keep it that way.
- What has been learned about the API is recorded, with dates, under "API
  notes" in `README.md`. Add to it when you learn something new.
- Nothing that identifies a person or an account goes in the repository: no
  real emails, reservation IDs or membership details in tests, examples or
  commit messages.
