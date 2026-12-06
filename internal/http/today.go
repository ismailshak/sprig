package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/ismailshak/sprig/internal/auth"
	"github.com/ismailshak/sprig/internal/push"
	"github.com/ismailshak/sprig/internal/schedule"
	"github.com/ismailshak/sprig/internal/store"
)

const todayPath = "/"

// DigestPath is the URL a digest notification or a reminder opens.
const DigestPath = todayPath

type today struct {
	logger    *slog.Logger
	queries   *store.Queries
	templates *Templates
	// now supplies the current time, so a test can fix the day.
	now    func() time.Time
	notify notifyActivity
	// wake has the digest job work out its next send again. The reminder
	// handlers call it after changing the reader's reminder.
	wake wakeJobs
	// sendDigest sends the reader today's digest when they press Send digest
	// now on the Remind me later sheet.
	sendDigest sendDigest
	// pushKey is the VAPID public key the reminders banner gives the browser
	// to subscribe with. It is empty when push is off. Neither the reminders
	// banner nor the Remind me later link is rendered then.
	pushKey string
}

func (h *today) show(w http.ResponseWriter, r *http.Request) {
	principal := PrincipalFrom(r)
	g, err := h.load(r.Context(), principal)
	if err != nil {
		h.templates.serverError(h.logger, w, r, "load the day", err)
		return
	}
	if strings.HasPrefix(r.Header.Get("HX-Target"), careRowPrefix) {
		h.templates.render(w, r, view{page: "today", fragment: "care-settled"}, newCareSettled(principal, g))
		return
	}
	h.templates.render(w, r, view{page: "today"}, newTodayPage(principal, g))
}

// todayBar holds the parts of Today's top bar that come from the account's
// memberships. Both fields are empty for an account in one garden it owns.
type todayBar struct {
	// owner is "Robin's garden" when the reader is not the garden's owner.
	owner string
	// gardens is every garden the account is in, one row each in the sheet.
	// The link that opens the sheet is rendered only when there is more than
	// one.
	gardens []gardenRow
}

// loadBar reads the gardens the account is in and takes the owner text from
// the one the session is on. That text is empty when the reader owns the
// garden and when nobody does.
func (h *today) loadBar(ctx context.Context, principal auth.Principal) (todayBar, error) {
	var bar todayBar
	held, err := liveGardens(ctx, h.queries, principal.User.ID, h.now())
	if err != nil {
		return bar, err
	}
	for _, m := range held {
		if m.Garden.ID == principal.Garden.ID && !m.ReaderOwns {
			bar.owner = ownerWord(m)
		}
	}
	bar.gardens = gardenRows(principal, held)
	return bar, nil
}

// graceWindow is how long a logged row stays on Today with an Undo button
// beside it. It is short because the page runs it as a timer.
const graceWindow = 4 * time.Second

// undoWindow is how long after logging a care the feed still shows an Undo
// button for it. It is longer than graceWindow because without JavaScript the
// page is not refreshed, so the button has to stay valid for as long as someone
// might still be looking at it. The stylesheet hides the feed's Undo when
// JavaScript is running.
//
// The window only decides whether to render the button. A button already on
// the page still works after the window closes, because rejecting a click the
// page offered is worse than undoing a minute late.
const undoWindow = 30 * time.Second

// collapseMS is the duration in milliseconds of the stylesheet's transition on
// a row being removed.
const collapseMS = 320

// gardenDay is the garden's schedules and recent care as of the reader's
// current time. The page and the sheet render from the same one so they agree
// on the schedule.
type gardenDay struct {
	lines  []schedule.Line
	day    schedule.Day
	cares  dayCares
	latest []store.CareEvent
	recent []store.ListRecentCareEventsRow
	plants int64
	// now is in the reader's timezone.
	now time.Time
	// bar is the top bar's owner text and its list of gardens. It is loaded
	// here because the log-care sheet and a rejected care time both render the
	// whole page when JavaScript is off.
	bar todayBar
	// reminders is the banner offering to turn on reminders in this browser.
	// It is nil with push off, and nil when the reader has turned every
	// notification type off, because subscribing a browser then sends it
	// nothing.
	reminders *remindersOffer
	// remindLater is nil with push off.
	remindLater *remindLaterFacts
}

func (h *today) load(ctx context.Context, principal auth.Principal) (gardenDay, error) {
	g := gardenDay{now: h.now().In(locationFor(principal.User))}

	bar, err := h.loadBar(ctx, principal)
	if err != nil {
		return g, err
	}
	g.bar = bar

	schedules, err := h.queries.ListCareSchedules(ctx, principal.Garden.ID)
	if err != nil {
		return g, fmt.Errorf("list the schedules: %w", err)
	}
	g.latest, err = h.queries.ListLatestCareEvents(ctx, principal.Garden.ID)
	if err != nil {
		return g, fmt.Errorf("list the latest care: %w", err)
	}
	g.recent, err = h.queries.ListRecentCareEvents(ctx, principal.Garden.ID, feedLength)
	if err != nil {
		return g, fmt.Errorf("list the recent care: %w", err)
	}
	g.plants, err = h.queries.CountPlants(ctx, principal.Garden.ID)
	if err != nil {
		return g, fmt.Errorf("count the plants: %w", err)
	}

	if h.pushKey != "" {
		preferences, err := h.queries.ListNotificationPreferences(ctx, principal.Membership.ID)
		if err != nil {
			return g, fmt.Errorf("read the notification preferences: %w", err)
		}
		if anyNotificationOn(preferences) {
			g.reminders = &remindersOffer{Key: h.pushKey, Subscribe: subscribePath}
		}
		state, err := h.queries.GetRemindLaterState(ctx, store.GetRemindLaterStateParams{
			UserID:       principal.User.ID,
			GardenID:     principal.Garden.ID,
			MembershipID: principal.Membership.ID,
			SendKey:      push.DigestKey(g.now),
		})
		if err != nil {
			return g, fmt.Errorf("read whether today's digest was sent: %w", err)
		}
		g.remindLater = &remindLaterFacts{
			hasBrowser: state.HasBrowser,
			digestOn:   notificationOn(preferences, digestKind),
			digestSent: state.DigestSent,
			digestAt:   push.DigestAt(int(principal.Membership.DigestHour), g.now),
		}
	}

	g.lines = schedule.Resolve(schedules, g.latest, g.now)
	g.day = schedule.Today(g.lines)
	g.cares = caresOf(g.day)
	return g, nil
}

// dayCares holds the schedules Today lists as rows, one slice per section.
type dayCares struct {
	overdue  []schedule.Line
	dueToday []schedule.Line
	comingUp []schedule.Line
}

// caresOf returns every overdue care, every care due today and every care in
// the Coming up window, each section ordered by due date. A plant can have rows
// in two sections, such as an overdue watering and a feed due tomorrow.
func caresOf(day schedule.Day) dayCares {
	var cares dayCares
	for _, rows := range [][]schedule.Row{day.Overdue, day.DueToday, day.ComingUp} {
		for _, row := range rows {
			for _, line := range row.Lines {
				switch {
				case line.State == schedule.Overdue:
					cares.overdue = append(cares.overdue, line)
				case line.State == schedule.DueToday:
					cares.dueToday = append(cares.dueToday, line)
				case line.ComingUp():
					cares.comingUp = append(cares.comingUp, line)
				}
			}
		}
	}
	slices.SortStableFunc(cares.overdue, schedule.CompareDue)
	slices.SortStableFunc(cares.dueToday, schedule.CompareDue)
	slices.SortStableFunc(cares.comingUp, schedule.CompareDue)
	return cares
}

// listed reports whether Today has a row for the plant's care of this type.
func (c dayCares) listed(plantID uuid.UUID, slug string) bool {
	for _, lines := range [][]schedule.Line{c.overdue, c.dueToday, c.comingUp} {
		for _, line := range lines {
			if line.Plant.ID == plantID && line.CareType.Slug == slug {
				return true
			}
		}
	}
	return false
}

// windows reports whether any care in the feed was recorded within the grace
// window. It reads the feed rather than latest because the Log care sheet on a
// row can log a care type the plant has no schedule for.
func (g gardenDay) windows() bool {
	for _, e := range g.recent {
		if g.now.Sub(e.CareEvent.RecordedAt) < graceWindow {
			return true
		}
	}
	return false
}

// plantLines returns one plant's schedules, in Resolve's order. An empty result
// means the garden does not have the plant, since ListCareSchedules leaves out
// archived plants.
func plantLines(lines []schedule.Line, plantID uuid.UUID) []schedule.Line {
	var out []schedule.Line
	for _, line := range lines {
		if line.Plant.ID == plantID {
			out = append(out, line)
		}
	}
	return out
}

type todayPage struct {
	Date   string
	Garden string
	// Owner is the text under the garden's name, "Robin's garden". It is empty
	// when the reader owns the garden and when nobody does.
	Owner string
	// Gardens is every garden the account is in, one row each in the sheet.
	// Switch is the href of the link after the garden's name that opens the
	// sheet. It is empty for an account in one garden, and the link is not
	// rendered then. Action is the URL each garden's form posts to, and Field
	// is the name of its hidden input. GardenSheet is true when the page is
	// rendered with the sheet open.
	Gardens     []gardenRow
	Switch      string
	Action      string
	Field       string
	GardenSheet bool
	Sheet       *sheet
	// RemindLaterSheet is nil unless the page is rendered with the Remind me
	// later sheet open.
	RemindLaterSheet *remindLaterSheet
	// Reminders is the banner offering to turn on reminders in this browser.
	// It is nil when the page does not offer it.
	Reminders *remindersOffer
	Head      todayHead
	Sections  []todaySection
	Feed      todayFeed
	// OOB is true when the body is rendered as an out-of-band swap, so a
	// response to one row can also replace the rest of the page.
	OOB bool
}

type todayHead struct {
	// Exactly one of Summary, Clear and Empty is set. Clear is used instead of
	// Empty while logged rows are still inside their grace windows, because the
	// empty state would say they had gone.
	Summary *todaySummary
	Clear   bool
	Empty   *todayEmpty
	OOB     bool
}

type todaySummary struct {
	Outstanding int
	Overdue     int
}

type todaySection struct {
	// ID is the HTML id of the section heading, so the section is a labelled
	// region.
	ID    string
	Title string
	// Alert colours the title. Only Overdue has it.
	Alert bool
	Rows  []careRow
	// RemindLater is the Remind me later link beside the section's title. It
	// is nil except on the first section when that is Overdue or Due today.
	RemindLater *remindLaterLink
	// Calendar is the URL of the link under the rows. Only Coming up has it,
	// because that section stops a week out and the calendar shows the
	// months after.
	Calendar string
}

type todayEmpty struct {
	Title string
	Line  string
	// Done shows the tick icon instead of the leaf.
	Done   bool
	Action *link
}

type link struct {
	Label string
	Href  string
}

// careSwap is the response to a swap of one row. The heading is included
// because logging the last outstanding care changes what it says. The feed is
// included because every log and undo adds or removes a line.
type careSwap struct {
	Row  careRow
	Head todayHead
	Feed todayFeed
}

// careSettled is the response when a row's grace window has closed. Only the
// heading is sent while other rows are still inside their windows, because
// replacing the body would remove them too. The feed is left out because a
// window closing adds no line to it.
type careSettled struct {
	Head todayHead
	Body *todayPage
}

func newCareSettled(principal auth.Principal, g gardenDay) careSettled {
	if g.windows() {
		return careSettled{Head: swapHead(principal, g)}
	}
	page := newTodayPage(principal, g)
	page.OOB = true
	return careSettled{Body: &page}
}

// careRow is the data the care-row fragment renders from, on a page load and
// on a swap.
type careRow struct {
	// ID is the id a swap targets. It uses the care type's slug rather than
	// its name, so renaming a type does not change it.
	ID string
	// Href opens the sheet for the row. Path is the URL the care button posts
	// to.
	Href string
	Path string
	Name string
	// Botanical is true when Name is the botanical name, shown in italics.
	Botanical bool
	Room      string
	// Picture is the URL of the plant's profile picture as a square, empty for
	// a plant with no picture.
	Picture string
	// Late is the overdue text, empty on a row that is not overdue.
	Late string
	// When is the due text on a row that is coming up, empty otherwise. When
	// it is set the row shows the quiet Log button instead of the care
	// button, since the care is not due yet.
	When string
	Care string
	Slug string
	// Icon is the name of the care type's icon.
	Icon string
	// Done marks a row whose care was just logged, and Said is its meta line.
	// Grace and Collapse are in milliseconds because the style attribute and
	// the trigger delay are written in them.
	Done     bool
	Said     string
	Undo     string
	Grace    int
	Collapse int
	// OOB sets hx-swap-oob on the row. It is true when the sheet opened from
	// one care's row logs another care that has a row of its own.
	OOB bool
}

// careRowPrefix starts every care row id, so a swap targeting a row can be
// told from any other.
const careRowPrefix = "care-"

func careRowID(plant store.Plant, careType store.CareType) string {
	return fmt.Sprintf("%s%s-%s", careRowPrefix, plant.ID, careType.Slug)
}

func newTodayPage(principal auth.Principal, g gardenDay) todayPage {
	cares, now := g.cares, g.now
	page := todayPage{
		Date:      now.Format("Monday 2 January"),
		Garden:    principal.Garden.Name,
		Owner:     g.bar.owner,
		Gardens:   g.bar.gardens,
		Action:    gardensPath,
		Field:     gardenField,
		Reminders: g.reminders,
		Feed:      newTodayFeed(principal, g),
	}
	if len(g.bar.gardens) > 1 {
		page.Switch = gardensPath
	}
	if lines := cares.overdue; len(lines) > 0 {
		page.Sections = append(page.Sections, todaySection{ID: "overdue", Title: "Overdue", Alert: true, Rows: careRows(lines, now)})
	}
	if lines := cares.dueToday; len(lines) > 0 {
		page.Sections = append(page.Sections, todaySection{ID: "due-today", Title: "Due today", Rows: careRows(lines, now)})
	}
	// remindLaterState returns nil unless something is overdue or due today.
	// Sections[0] is one of those two here.
	if link := g.remindLaterState(principal.Membership.RemindAgainAt).link(); link != nil && len(page.Sections) > 0 {
		page.Sections[0].RemindLater = link
	}
	if lines := cares.comingUp; len(lines) > 0 {
		page.Sections = append(page.Sections, todaySection{ID: "coming-up", Title: "Coming up", Rows: careRows(lines, now), Calendar: calendarPath})
	}

	page.Head = newTodayHead(principal, g)
	return page
}

// newTodayHead builds the heading for a page load. The summary counts rows, the
// same as the counts beside the Overdue and Due today titles.
func newTodayHead(principal auth.Principal, g gardenDay) todayHead {
	if outstanding := len(g.cares.overdue) + len(g.cares.dueToday); outstanding > 0 {
		return todayHead{Summary: &todaySummary{Outstanding: outstanding, Overdue: len(g.cares.overdue)}}
	}
	return todayHead{Empty: newTodayEmpty(principal, g)}
}

// swapHead builds the heading for a swap response. Clear is only set here,
// because a page load never renders a row inside a grace window.
func swapHead(principal auth.Principal, g gardenDay) todayHead {
	head := newTodayHead(principal, g)
	if head.Empty != nil && g.windows() {
		head = todayHead{Clear: true}
	}
	head.OOB = true
	return head
}

// daySentence is the summary bar as one sentence, for the announcement a swap
// makes: "3 tasks due today, 1 of them overdue." It renders the bar's own
// templates, so the bar and the sentence hold the same words.
func (h *today) daySentence(ctx context.Context, head todayHead) string {
	switch {
	case head.Summary != nil:
		return strconv.Itoa(head.Summary.Outstanding) + " " + h.templates.sentence(ctx, "today", "day-due-words", head.Summary)
	case head.Clear:
		return h.templates.sentence(ctx, "today", "day-clear-words", nil)
	case head.Empty != nil:
		return head.Empty.Title + "."
	}
	return ""
}

// loggedAnnouncement is the sentence the live region gets after care is logged
// from Today: what was logged, what is left, and where Undo is. The row's Undo
// goes when the undo window closes, so the sentence also points at Activity.
func (h *today) loggedAnnouncement(ctx context.Context, principal auth.Principal, plant store.Plant, careType store.CareType, event store.CareEvent, head todayHead) string {
	return whoDidSentence(principal, plant, careType, event) + " " + h.daySentence(ctx, head) + " Undo from the row now, or from Activity later."
}

// whoDidSentence returns the sentence saying what was logged, such as "You
// watered Doris." It starts the announcement on Today and is the whole
// announcement on a plant's page.
func whoDidSentence(principal auth.Principal, plant store.Plant, careType store.CareType, event store.CareEvent) string {
	who, did := whoDid(principal, principal.User.DisplayName, event, careType)
	return who + " " + did + " " + plant.DisplayName() + "."
}

// newTodayEmpty picks which empty state to show. The tick means something was
// finished, so a day with nothing scheduled gets the leaf. The next-up line and
// the link to the plant list are shown only when Coming up is empty, since
// otherwise that section says the same thing.
func newTodayEmpty(principal auth.Principal, g gardenDay) *todayEmpty {
	if g.plants == 0 {
		// The link is shown only to a reader who may create a plant, since the
		// route refuses anyone else.
		empty := &todayEmpty{
			Title: "No plants yet",
			Line:  "Add a plant to see its tasks here.",
		}
		if principal.Can(auth.PlantCreate) {
			empty.Action = &link{Label: "Add plant", Href: newPlantPath}
		}
		return empty
	}

	empty := &todayEmpty{Title: "Nothing due today"}
	if caredForOn(g.latest, g.now) {
		empty.Done = true
		empty.Title = "All done for today"
		empty.Line = "Nothing else is due."
	}
	if len(g.cares.comingUp) > 0 {
		return empty
	}
	if len(g.day.Next) > 0 {
		empty.Line = nextLine(g.day.Next, g.now)
	}
	empty.Action = &link{Label: "See all plants", Href: "/plants"}
	return empty
}

// caredForOn reports whether any event in latest was performed on now's date
// in now's timezone. latest leaves out care with no schedule because that care
// never had a row on Today. A skip counts because it clears its row as a
// watering does.
func caredForOn(latest []store.CareEvent, now time.Time) bool {
	y, m, d := now.Date()
	for _, e := range latest {
		if ey, em, ed := e.PerformedAt.In(now.Location()).Date(); ey == y && em == m && ed == d {
			return true
		}
	}
	return false
}

func careRows(lines []schedule.Line, now time.Time) []careRow {
	out := make([]careRow, 0, len(lines))
	for _, line := range lines {
		out = append(out, newCareRow(line, now))
	}
	return out
}

func newCareRow(line schedule.Line, now time.Time) careRow {
	r := careRow{
		ID:        careRowID(line.Plant, line.CareType),
		Href:      sheetPath(line.Plant.ID, line.CareType.Slug),
		Path:      logPath(line.Plant.ID),
		Name:      line.Plant.DisplayName(),
		Botanical: line.Plant.BotanicalOnly(),
		Picture:   squarePicturePath(line.Plant),
		Care:      line.CareType.Name,
		Slug:      line.CareType.Slug,
		Icon:      line.CareType.Icon,
	}
	if line.Plant.Location != nil {
		r.Room = *line.Plant.Location
	}
	switch line.State {
	case schedule.Overdue:
		r.Late = overdueWord(line, now)
	case schedule.Upcoming:
		r.When = comingWord(line, now)
	}
	return r
}

// feedLength is how many events the feed at the bottom of Today shows. A
// household of two or three logs about five cares a day, and the whole log is
// on Activity.
const feedLength = 5

// todayFeed is its own element so a swap response to one row can replace it
// alongside the row.
type todayFeed struct {
	Lines []feedLine
	OOB   bool
}

type feedLine struct {
	Who   string
	Did   string
	Plant string
	When  string
	// Undo is the URL the line's form posts to delete the event. Empty when
	// the reader may not undo it.
	Undo string
}

func newTodayFeed(principal auth.Principal, g gardenDay) todayFeed {
	feed := todayFeed{Lines: make([]feedLine, 0, len(g.recent))}
	for _, e := range g.recent {
		feed.Lines = append(feed.Lines, newFeedLine(principal, e, g.now))
	}
	return feed
}

func newFeedLine(principal auth.Principal, e store.ListRecentCareEventsRow, now time.Time) feedLine {
	line := feedLine{
		Plant: e.Plant.DisplayName(),
		When:  feedWhen(e.CareEvent.PerformedAt, now),
	}
	line.Who, line.Did = whoDid(principal, e.PerformedByName, e.CareEvent, e.CareType)
	if mayUndo(principal, e.CareEvent, now) {
		line.Undo = undoFormPath(e.CareEvent.PlantID, e.CareEvent.ID)
	}
	return line
}

// mayUndo reports whether a feed line shows Undo. The event has to be the
// reader's own and inside undoWindow, since undo is for a care just logged.
// The delete itself is limited only by capability, so a button rendered inside
// the window still works after it closes.
func mayUndo(principal auth.Principal, e store.CareEvent, now time.Time) bool {
	if e.PerformedBy != principal.User.ID || now.Sub(e.RecordedAt) >= undoWindow {
		return false
	}
	return principal.Can(auth.CareDeleteOwn) || principal.Can(auth.CareDeleteAny)
}

// swapFeed builds the feed for a swap response. It is out of band because the
// swap targets a row.
func swapFeed(principal auth.Principal, g gardenDay) todayFeed {
	feed := newTodayFeed(principal, g)
	feed.OOB = true
	return feed
}
