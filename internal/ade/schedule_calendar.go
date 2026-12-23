package ade

import (
	"net/http"
	"time"
)

const (
	calendarSpan  = 62                       // days in one answer
	calendarAhead = 2 * 366 * 24 * time.Hour // days beyond that are answered without runs
)

// scheduledDay is how often a schedule runs on a day, and when first.
type scheduledDay struct {
	Schedule string `json:"schedule"`
	Date     string `json:"date"` // yyyy-mm-dd in the Daemon's time zone
	At       int64  `json:"at"`
	Count    int    `json:"count"`
}

type scheduleCalendar struct {
	Timezone string         `json:"timezone"` // "" when the host does not say
	Offset   int            `json:"offset"`   // now, in minutes east of UTC
	Now      int64          `json:"now"`
	Days     []scheduledDay `json:"days"`
}

// calendar answers with the runs that are to come from one day to another
// (from and to, both included), by schedule and day. They are not stored: what
// a schedule does when it is due may change them.
func (c *scheduler) calendar(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	now := c.now()
	from, err := time.ParseInLocation(time.DateOnly, r.URL.Query().Get("from"), c.loc)
	to, bad := time.ParseInLocation(time.DateOnly, r.URL.Query().Get("to"), c.loc)
	if err != nil || bad != nil || to.Before(from) || to.After(from.AddDate(0, 0, calendarSpan-1)) {
		http.Error(w, "달력의 기간을 확인하세요.", http.StatusBadRequest)
		return
	}
	rows, err := c.read(r.Context(), "WHERE enabled=1 ORDER BY created,id")
	if err != nil {
		http.Error(w, "예약을 읽지 못했습니다.", http.StatusInternalServerError)
		return
	}
	end := to.AddDate(0, 0, 1)
	if last := now.Add(calendarAhead); end.After(last) {
		end = last
	}
	_, offset := now.In(c.loc).Zone()
	out := scheduleCalendar{Timezone: c.zone, Offset: offset / 60, Now: now.UnixMilli(), Days: []scheduledDay{}}
	for _, sc := range rows {
		out.Days = append(out.Days, c.days(sc, from, end)...)
	}
	writeJSON(w, out)
}

// days lists the runs of a schedule on the days from one to another, the last
// one not included.
func (c *scheduler) days(sc schedule, from, to time.Time) []scheduledDay {
	var out []scheduledDay
	run, ok := time.UnixMilli(sc.Next), sc.Next > 0
	for ok && run.Before(to) {
		y, m, d := run.In(c.loc).Date()
		day := scheduledDay{Schedule: sc.ID, Date: run.In(c.loc).Format(time.DateOnly), At: run.UnixMilli(), Count: 1}
		if step := time.Duration(sc.Every) * time.Minute; sc.Repeat == repeatInterval && step > 0 {
			day.Count += int((time.Date(y, m, d+1, 0, 0, 0, 0, c.loc).Sub(run) - 1) / step)
			if sc.MaxRuns > 0 {
				day.Count = min(day.Count, sc.MaxRuns-sc.Runs)
			}
			run = run.Add(time.Duration(day.Count-1) * step)
		}
		if !run.Before(from) {
			out = append(out, day)
		}
		sc.Runs += day.Count
		var next int64
		next, ok = c.following(sc, run)
		run = time.UnixMilli(next)
	}
	return out
}
