# barrys

An unofficial command-line client for Barry's, and what it takes to drive it
from a [Claude Code cloud session](https://code.claude.com/docs/en/claude-code-on-the-web):
ask Claude what is on tomorrow, book a class, move your spot or cancel, in
plain words and from your phone. Your Barry's login stays in your own Claude
account and is sent to Barry's and nowhere else.

It covers the class schedule, spot availability, your reservations,
memberships and credits, what is for sale, and booking, moving and cancelling.

**Read this first.** This is not made, endorsed or supported by Barry's or by
Mariana Tek, whose booking system Barry's uses. It talks to the same API as
the booking page on barrys.com. That API is undocumented and can change
without notice, and automated access may be against Barry's terms of use:
read them and decide for yourself. It acts on your real account. A booking
spends a class from your membership or credits, and a late cancel can cost a
fee.

## Use it from Claude

You need a Barry's account, a GitHub account, and Claude Code on the web
([claude.ai/code](https://claude.ai/code), or the Code tab of the Claude
mobile app).

You do not need a repository of your own, and nothing has to be installed on
GitHub. A session runs straight from this repository, and what is yours, your
login and your preferences, is kept in an environment in your Claude account.

### 1. Connect GitHub

Sign in at [claude.ai/code](https://claude.ai/code) and connect GitHub when it
asks: you sign in at GitHub and approve one request, once. That is what lets
a session fetch a public repository such as this one. If it goes on to offer
the Claude GitHub App, choose **Skip**. The app is for private repositories.

### 2. Create an environment

The environment is where your login lives. Open the environment selector (the
first control under the message box), choose **New environment**, and fill it
in:

| Field | Value |
|---|---|
| Network access | **Limited** |
| Allowed domains | `barrysbootcamp.marianatek.com` |
| Allow package managers | checked, as it is by default |
| Environment variables | `BARRYS_EMAIL=you@example.com` and `BARRYS_PASSWORD=…`, one per line. A third line, `BARRYS_PREFS=…`, comes later, from your first session |
| Setup script | empty |

That one domain is Barry's booking system, and it is all the CLI talks to.
The program has no dependencies to download. The package-manager allowance
matters only if the session's Go is older than `go.mod` asks for, in which
case Go fetches a newer toolchain through it.

Checked from a cloud session on 2026-12-08: the VM had Go 1.26.0, and the
login, every account read and both dry runs passed with only that one domain
added.

### 3. Start a session

Open [claude.ai/code?repositories=davefinster/barrys](https://claude.ai/code?repositories=davefinster/barrys).
That link opens Claude Code with this repository already chosen. Choose your
environment in the selector under the message box, and send a first message,
such as "Check that my Barry's login works". When the session starts, a hook
builds the CLI and tells Claude whether your login is set, whether Barry's
answers, and what your preferences are.

The first time, Claude offers to set up your preferences: your home studio,
any others you go to, where in the room you like to start, and your usual
times. It looks each of them up at Barry's as you go, so you choose from real
studios and real spots. Then it gives you one line, `BARRYS_PREFS=…`, to add
to the environment's variables beside your login. Every session started after
that already knows them, and nothing is committed anywhere.

After that, ask in plain words:

- "What's on tomorrow morning?"
- "Book me the 6:10 on Thursday."
- "Is T-12 free in that class? Move me there."
- "What have I got booked this week?"
- "Cancel Friday."

### What Claude will and will not do

`CLAUDE.md` holds the rules a session follows:

- It reads freely: schedules, spot maps, your reservations and credits.
- Before it books a class or moves a spot it does a dry run, which validates
  everything and changes nothing, shows you the class, the payment and the
  spot, and waits for your yes. A yes to one class is not a yes to another.
- Before it cancels, it names the reservation and waits for your yes. If the
  cancel would cost you a class or a fee, the CLI refuses, Claude shows you
  why, and it goes ahead only if you then say to.
- Your preferences decide what it suggests and which spot it tries first.
  They are never taken as a yes.
- It does not print your login.
- It changes nothing in the repository. The one file it writes,
  `preferences.json`, is ignored by git and is committed only if you ask.

These are instructions that Claude follows, not a lock. A cloud session does
not stop to ask you before each command it runs, so they are the only check
there is.

### Where your login goes

- **Where it is kept:** in the environment's variables, which Anthropic stores
  for your Claude account. They are not treated as secrets: anyone who can
  use the environment can read them, and so can any command a session runs.
- **Where it is sent:** to the login form at `barrysbootcamp.marianatek.com`,
  over TLS. That is the same form the booking page on barrys.com shows you.
  The CLI sends it nowhere else, and with network access set to Limited the
  session can reach little else.
- **What comes back:** a token, good for a week, kept in
  `~/.config/barrys/token.json` on the session's machine. That machine is
  thrown away after the session, so each new session logs in again.
- **Who is not involved:** there is no server of the author's, or of anyone
  else's, between you and Barry's. Nothing is collected and nothing phones
  home.

What you are trusting is Anthropic with the environment, Claude to follow
`CLAUDE.md`, and the code in this repository, which is short enough to read:
`client.go` has the login and every request. A session runs whatever is on
this repository's `main` branch on the day it starts. If you would rather it
ran code that changes only when you change it, see
[A copy of your own](#a-copy-of-your-own).

### If something does not work

| What you see | What to do |
|---|---|
| "BARRYS_EMAIL or BARRYS_PASSWORD is not set" | Add both to the environment's variables and start a new session. Do not paste them into the conversation. |
| "Barry's API does not answer from here" | Add `barrysbootcamp.marianatek.com` to the environment's allowed domains. |
| "login failed: …" | Barry's refused the email and password. Check them on barrys.com. A password with quotes, spaces, `#` or `$` in it may need quoting, as in a `.env` file. |
| "building ./barrys failed" | Most likely the session's Go is older than `go.mod` asks for and could not fetch a newer one. Check **Allow package managers**. |
| Claude asks for your preferences again in every session | The `BARRYS_PREFS` line is not in the environment's variables. Set them up once more, or ask for "the line for my preferences", and add it. It takes effect in sessions started afterwards. |
| "$BARRYS_PREFS: its value …" | The line was cut short or changed when it was pasted. Ask Claude for it again and replace the whole line. |

## Preferences

Your preferences are what you usually want, so that nobody has to ask each
time. Claude writes them with you. They are one small JSON document, plain
enough to edit by hand, and `preferences.example.json` is a complete one:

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

| Field | What it does |
|---|---|
| `home_studio` | The studio of every command that is not given `-location`. Its `timezone` decides what "today" is, unless `TZ` is set. `id`, `name` and `timezone` are a row of `barrys -list-locations`. |
| `other_studios` | Other studios you go to. The CLI does nothing with them; Claude uses them when you name one. |
| `start` | Where in the room you like to start, most wanted first: spot names such as `T-12` and spot types such as `Treadmill`, in any mix. See below. |
| `notes` | Anything else Claude should keep in mind when it suggests a class. The CLI does nothing with them. |

Every field is optional. A field the program does not know, or a value it
cannot use, is an error. It stops every command except `prefs` and
`-list-locations` until it is fixed: half-read preferences would send you to
the wrong studio or the wrong spot without a word. `barrys prefs` prints them
as the program understands them, and `barrys prefs -check` also compares
their studios with Barry's own list.

### Where they are kept

In one of two places. The program uses the first it finds.

1. **`preferences.json`**, in the current directory or beside the program.
   On your own machine this is all you need. Git ignores the file.
2. **The `BARRYS_PREFS` environment variable**, which holds the same document
   on one line. This is how preferences last between cloud sessions. A cloud
   session's machine is thrown away afterwards, files and all, and the
   environment's variables are what the next one starts with.

In a cloud session the two work together. Claude writes `preferences.json`,
checks it, and runs `barrys prefs -env`, which prints the line:

```
BARRYS_PREFS=eyJob21lX3N0dWRpbyI6eyJpZCI6Ijk1OTUiLCJuYW1lIjoiV2VzdCBIb2xse…
```

You add that line to the environment's variables: the environment selector,
the settings icon beside your environment, **Environment variables**, then
**Save changes**. Sessions started after that begin with your preferences.
To change one later, tell Claude. It gives you a new line to put in place of
the old one.

The line is the JSON document in base64. A document like this is full of
quotes, spaces and apostrophes, which a `.env`-style field gives meanings of
its own, and letters and digits come through untouched. It is encoding, not
encryption: `barrys prefs` shows what is in it. The bare JSON works in the
variable too, for instance when you export it yourself in a shell.

If you would rather keep the file in a repository, that takes
[a copy of your own](#a-copy-of-your-own). Add the file there with
`git add -f preferences.json` and commit it. A session started from that
repository reads the file, and the file wins over the variable.

**Who can read them:** in the environment, anyone who can use the
environment, the same as your login. In a repository, anyone who can see it.
They hold your studio and your habits, and no login.

### How `start` is used

When `book` or `change-spot` is not given `-spot`, it takes the first entry of
`start` that has a free spot. A spot type means that type's lowest-numbered
free spot. An entry that matches nothing in the room is skipped, so one list
serves every studio you go to as long as it ends with types. A dry run prints
the choice, and why, before anything is booked:

```
Spot       T-14 (Treadmill) — preference 2 of 4 (T-14)
```

If nothing on the list is free it takes the first free spot in the room,
treadmills first, and that line says so instead. The names of spot types are
whatever `barrys spots -class <id>` prints for a class at your studio.

## The CLI

It needs [Go](https://go.dev/dl/) 1.26 or newer and nothing else.

```
go build -o barrys .
```

```
barrys -list-locations                every studio, with location and region IDs
barrys                                today at your home studio
barrys -location 9595,9668            today at those studios
barrys -date 2026-08-07 -days 3       three days starting Aug 7
barrys -region 9635                   every studio in a region
barrys -json                          machine-readable output (pipe to jq)

barrys reservations                          your upcoming reservations
barrys credits [-all]                        memberships and class credits
barrys buy [-location 9595] [-all]           packages and memberships for sale, with the price per class
barrys recommend [-location 9595]            the cheapest plan for how often you actually go
barrys spots -class 1234567                  spot map: free and taken, by spot type
barrys book -class 1234567 -dry-run          validate everything, book nothing
barrys book -class 1234567 -spot T-20        book
barrys change-spot -class 1234567 -spot T-2  move an existing booking to another spot
barrys cancel -reservation 7654321           cancel (or -class <id> to look the reservation up)
barrys prefs [-check]                        your preferences as understood
barrys prefs -env                            the same, as one line for an environment's variables
barrys probe [-json]                         live check of every read-only and dry-run path
```

The schedule is public. Everything about your account needs the login:

```
export BARRYS_EMAIL='you@example.com'
export BARRYS_PASSWORD='…'
```

(`-email` and `-password` also work, but environment variables keep the
password out of `ps` and your shell history.)

```
Wednesday, August 5, 2026 — 8 classes

TIME      CLASS                                    ID       INSTRUCTOR  AVAIL  SPOT BREAKDOWN                           STATUS
6:00 AM   RUN x LIFT: Chest, Back, & Abs (50 min)  1234567  Alex R.     24/47  main 21 · 2nd 3 · stby 2/2 · wait 10/10  open
5:20 PM   RUN x LIFT: Chest, Back, & Abs (50 min)  1234575  Jordan P.   30/47  main 30 · 2nd 0 · stby 1/1 · wait 10/10  BOOKED ✓
```

- **AVAIL** is open spots / class capacity.
- **SPOT BREAKDOWN** is open spots by kind: `main` (primary), `2nd`
  (secondary), and `stby` (standby) and `wait` (waitlist) as open/capacity.
- **STATUS** is `open`, `FULL · N waitlist open`, `booking opens …` or
  `CANCELLED`, and, when logged in, `BOOKED ✓`, `WAITLISTED ✓` or
  `GUEST BOOKED ✓` for your own reservations.

What the commands do that is not obvious:

- **`book`** pays with the first usable option on the account, memberships
  before credits. Without `-spot` it chooses as described under Preferences.
  `-type standby` or `-type waitlist` joins the standby list or waitlist of a
  full class; both are implemented and have never been tested, because that
  takes a full class.
- **Booking windows.** A class opens for booking some days ahead, and how
  many depends on what pays for it: each membership has its own rule ("Reserve
  from 12:00 PM 7 days in advance"). `book` works out when that window opens
  for the class. A dry run fails while it is still ahead and says when it
  opens. A real booking is sent anyway, since only Barry's knows for sure,
  and its refusal is followed by the same explanation. The schedule's
  `booking opens …` is not that time: see the API notes.
- **`cancel`** asks Barry's what the cancel would cost first. It refuses one
  that costs a usage, a credit or a fee unless you pass `-force`. An early
  cancel gives the usage or credit back.
- **`change-spot`** moves a booking to another spot in the same class without
  touching the payment. It checks the destination against the live spot map,
  where `-dry-run` stops, and Barry's rejects the move if someone holds that
  spot.
- **`recommend`** assumes the account holds no credits or membership. It
  estimates how often you go from your checked-in reservations (the last 12
  weeks, or longer when there is little to go on; late cancels and no-shows
  are left out), then prices every membership and class pack at the studio
  for that rate and ranks them by monthly cost.

The login is the booking page's own OAuth flow, done without a browser:
authorization code with PKCE, the hosted login form, then the code exchange.
The token lasts 7 days, is cached in `~/.config/barrys/token.json` (mode
0600), and is refreshed when it runs out.

## Probe

`barrys probe` is a live check of every read-only and dry-run path against
the real Barry's. Unit tests can stay green while an unofficial API drifts
underneath them; this is the check that tells.

```
barrys probe          progress as it goes
barrys probe -json    a JSON report on stdout, progress on stderr
```

It reads the studio list and the buy page, logs in, reads the schedule (and
checks it against the account's own reservations), a class's spot map, the
reservations, the credits and the plan recommendation, and runs the exact
validation `book` and `change-spot` do, stopping where they do before any
POST. Nothing it does creates, changes or cancels a reservation.

The exit code carries the verdict: 0 healthy; 1 **client**, meaning a 4xx, a
response that stopped parsing or a broken invariant, which a change to this
program can plausibly fix; 2 **upstream**, meaning a 5xx, a 429 or a network
failure, which is Barry's outage. States of the world that are nobody's
fault, such as no bookable class right now, are skips.

It needs the login and a studio (`-location`, or the home studio). Its output
names your memberships and bookings, so do not run it where the output is
public, such as the Actions log of a public repository.

## A copy of your own

Nothing above needs one. There are two reasons to want one anyway:

- **The code changes only when you change it.** A session on this repository
  runs whatever is on its `main` branch that day, with your login within
  reach. A copy stays as it is until you update it.
- **You can commit to it:** your preferences, if you would rather keep them
  in a file than in the environment, or changes of your own. A session
  cannot push to this repository.

On this repository's GitHub page choose **Use this template**, then **Create a
new repository**. Make it **Private** if your preferences will go in it. A
private repository can be used only once the
[Claude GitHub App](https://github.com/apps/claude/installations/new) is
installed on it. A public one needs nothing. Then start your sessions on the
copy: choose it in the repository selector under the message box.

A fork works too and is easier to keep up to date. A fork of a public
repository is always public.

### Updating it

A copy made from the template does not follow this repository. When Barry's
changes something and a fix lands here, bring it over from a checkout of your
copy:

```
git fetch https://github.com/davefinster/barrys main
git merge --allow-unrelated-histories -X theirs FETCH_HEAD
```

That takes this repository's version of every file it has, and leaves a
`preferences.json` you have committed alone. Read what changed before you
push it: this is the code that handles your login. A fork is updated with
GitHub's **Sync fork** instead.

## API notes

Learned by watching the booking page, from 2026-08-05 on. None of it is
documented by Barry's.

- Tenant: `https://barrysbootcamp.marianatek.com`. The OAuth client ID in
  `-client-id` is the public one in the barrys.com booking widget
  (`window.__MT_CONFIG__` at
  `https://barrysbootcamp.marianaiframes.com/integrations`).
- `GET /api/customer/v1/classes?min_start_date=&max_start_date=&location=a,b&page_size=100`
  is paginated by `next`. Several locations are **comma-separated**;
  repeating the `location` parameter does not union them. `region=<id>`
  fetches a whole region.
- Timezones: `GET /api/customer/v1/locations` names some studios' zones by
  old aliases such as `US/Pacific`, which newer systems no longer ship. The
  program embeds the timezone database for that reason.
- Quirk: in the classes *list* response, `spot_options.primary_capacity` and
  `secondary_capacity` are summed across all the classes returned. Only
  `GET /api/customer/v1/classes/{id}` has the per-class values, so the CLI
  does not display them. The availability numbers are right per class.
- The `o/token/` password grant is disabled for this client
  (`unauthorized_client`), hence the browser flow done by hand.
- Account and booking endpoints need a Bearer token and take **no trailing
  slash**: `/me/reservations/` is a 404 where `/me/reservations` works.
  - `GET /api/customer/v1/me/reservations?is_upcoming=true&ordering=class_start_datetime`.
    Each reservation has `is_booked_by_me` and `is_booked_for_me`. A spot the
    account booked for a guest has `is_booked_for_me: false`, and the class,
    in the schedule and in its detail, then carries
    `is_user_guest_reserved: true` while `is_user_reserved` stays false.
    There is no guest counterpart of `is_user_waitlisted` (2026-11-26), so
    nothing in the schedule is sure to mark a waitlist entry made for a
    guest.
  - Reservation history statuses seen: `check in`, `penalty cancel`,
    `graced cancel`, `penalty no show`, `graced no show`, `class cancelled`.
  - `GET /api/customer/v1/me/memberships` and `/me/credits`. Credit entries
    carry name, remaining, total, used, expiration and guest validity.
    Memberships carry `remaining_usage_count` and `customer_usage_limit`
    (null means unlimited).
  - Pagination differs by family: schedule endpoints use a top-level `next`
    URL, the `/me/*` endpoints use JSON:API-style `links.next`, and
    `/me/credits` defaults to 10 a page.
  - `GET /api/customer/v1/locations/{id}/buy-page` is public. It is the
    `/buy/{id}` page of the widget: `buy_page_sections[].product_listings[]`
    with a price, a `product_type` (`credits`, `memberships`, gift cards and
    so on) and `product_display_attributes` name/value pairs ("Credit
    Quantity", "Usage Interval Limit", "Payment Interval" as DY/WK/MO/YR, an
    expiration), from which `buy` works out the price per class.
  - `GET /api/customer/v1/classes/{id}`: with a token the response adds
    `layout.spots[]` (id, name, spot_type, x/y position, `is_available`).
  - `GET /api/customer/v1/classes/{id}/payment_options` returns
    `user_payment_options[]`. One is usable when its `error_code` is null. A
    membership option has an ID like `membership-<id>` and carries the
    membership as `membership_payment`.
  - Booking windows (2026-12-08). A membership's `booking_window_display`
    ("Reserve from 12:00 PM 7 days in advance") is its own rule: that many
    days before the class's date, at that time in the studio's timezone.
    Quirk: the space before AM/PM is a narrow no-break space (U+202F).
    Barry's applies the rule only in the reservation POST, to the option the
    POST names. Nothing sent before that applies it:
    - A class's `booking_start_datetime` is, logged in, the widest window
      among the account's memberships, even one that ends before the class
      and so cannot pay for it. Logged out it is the studio's default.
    - `payment_options` gives a membership no `error_code` for a class whose
      booking has not opened for it, or for anyone.

    So an account with a 10-day membership about to end and a 7-day one to
    follow is shown classes as open three days before it can book them.
    `window.go` reads the paying option's own rule instead.
  - `POST /api/customer/v1/me/reservations` with
    `{"class_session":{"id":…},"spot":{"id":…},"reservation_type":"standard",
    "payment_option":{"id":…},"is_booked_for_me":true}` returns the
    reservation. A validation failure is an HTTP 422 and creates nothing.
  - `GET /api/customer/v1/me/reservations/{id}/cancel_penalty` returns
    `{is_penalty_cancel, message}`, and `POST …/{id}/cancel` cancels (the
    status becomes "standard cancel" on an early cancel). Quirk:
    `is_penalty_cancel` is also true on free cancels days before class, with
    the message "By canceling, you will not lose a usage and you will not be
    charged a fee." So that message overrides the flag.
  - `POST /api/customer/v1/me/reservations/{id}/swap_spots` with
    `{"spot": "<spot id>"}` moves the reservation to a free spot in the same
    class, and is a 422 if the destination is held or taken, leaving the
    reservation as it was. Quirk: the endpoint's own OPTIONS docstring shows
    a `{"data": {"spot": …}}` body, which the live tenant answers with a 422
    ("spot does not exist"). The flat shape is the one that works.

The program writes through those three endpoints only: create, cancel and
swap_spots. `cancel` and `change-spot` each act on one reservation ID.

## Development

```
gofmt -l . && go vet ./... && go test ./...
```

The tests run against a fake of the API on localhost and need no login. CI
runs the same three commands and never logs in to Barry's. `CLAUDE.md` has
the rules for changing the code, among them: no dependencies outside the
standard library, and nothing in the repository that identifies a person or
an account.

## License

[MIT](LICENSE).
