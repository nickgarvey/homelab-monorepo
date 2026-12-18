// `wow-trade autoplan`: writes the plan after a new Auctionator scan of 110 by
// the bank alt, without a Claude session (the user's rule, 2026-12-14): on
// talos a watcher runs it at every game save (modules/desktop/wow/
// auto-plan.nix). The user scans at the Stormwind auctioneer for the bargain
// list anyway; the plan is written while they buy the bargains, and the
// "WoW plan written" notification says to /reload for the buy list. Every
// other save rewrites the advice, so what was bought since is priced.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// AutoPlanScanAge: a scan older than this starts no plan (a save long after
// the visit, or the first save after the watcher starts).
const AutoPlanScanAge = 30 * time.Minute

// ScanRecord is one line of `wow-addons scans`: a whole-house scan
// Bargains.lua recorded.
type ScanRecord struct {
	Time      int64  `json:"time"`
	House     int    `json:"house"`
	Character string `json:"character"`
}

func readScans() ([]ScanRecord, error) {
	cmd := exec.Command("wow-addons", "scans")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("wow-addons scans: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var out []ScanRecord
	sc := bufio.NewScanner(&stdout)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var s ScanRecord
		if err := json.Unmarshal(line, &s); err != nil {
			return nil, fmt.Errorf("wow-addons scans: %v", err)
		}
		out = append(out, s)
	}
	return out, sc.Err()
}

// autoPlanDue is the newest scan of 110 by the bank alt when it is newer
// than the last one handled and under AutoPlanScanAge old; else false and
// why not. Pure.
func autoPlanDue(scans []ScanRecord, handled int64, now time.Time) (ScanRecord, bool, string) {
	var newest ScanRecord
	for _, s := range scans {
		if s.House == HouseAlliance && sameCharacter(s.Character, BankAlt) && s.Time > newest.Time {
			newest = s
		}
	}
	switch {
	case newest.Time == 0:
		return newest, false, "no scan of 110 by " + BankAlt + " recorded"
	case newest.Time <= handled:
		return newest, false, "the newest scan of 110 is planned already"
	case now.Sub(time.Unix(newest.Time, 0)) > AutoPlanScanAge:
		return newest, false, fmt.Sprintf("the newest scan of 110 is over %s old", dur(AutoPlanScanAge))
	}
	return newest, true, ""
}

func autoPlanState() string {
	return filepath.Join(filepath.Dir(plansDir()), "autoplan.last")
}

func readHandled() int64 {
	b, err := os.ReadFile(autoPlanState())
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

// runAutoPlan plans at 110 when autoPlanDue says so, at the newest plan
// record's interval; at any other save it rewrites the advice (plan writes
// it too). A failed freshness gate writes nothing and leaves the
// scan unhandled, so the next save tries again once the user has refreshed
// what the notification names.
func runAutoPlan(now time.Time, w io.Writer) (int, error) {
	scans, err := readScans()
	if err != nil {
		return 2, err
	}
	scan, due, why := autoPlanDue(scans, readHandled(), now)
	recs, err := readPlanRecords(plansDir())
	if err != nil {
		return 2, err
	}
	h := adviceInterval(recs)
	if !due {
		// The save may hold buys made since the last plan (the bargains,
		// bought after the plan was written): price them now, so a /reload
		// shows them (the user's rule, 2026-12-15).
		fmt.Fprintln(w, "no plan: "+why+"; refreshing the advice")
		refreshAdvice(now, h, w)
		return 0, nil
	}
	var out bytes.Buffer
	code, err := run([]string{"plan", "--interval", fmt.Sprintf("%dh", h), "--at", "110"}, &out, now)
	if err != nil {
		return code, err
	}
	var r PlanReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		return 2, fmt.Errorf("plan output: %v", err)
	}
	if code == 1 {
		body := strings.Join(r.GateProblems, "\n")
		notify("WoW plan not written", body)
		fmt.Fprintf(w, "no plan: the freshness gate failed:\n%s\n", body)
		return 0, nil
	}
	if err := os.WriteFile(autoPlanState(), []byte(strconv.FormatInt(scan.Time, 10)+"\n"), 0o644); err != nil {
		return 2, err
	}
	if r.Record == "" {
		fmt.Fprintf(w, "%s: nothing written (%s)\n", r.Name, strings.Join(r.Notes, "; "))
		return 0, nil
	}
	// The report beside the record, for the skill's review afterwards.
	var md bytes.Buffer
	writePlanMarkdown(&md, &r)
	if err := os.WriteFile(strings.TrimSuffix(r.Record, ".json")+".md", md.Bytes(), 0o644); err != nil {
		return 2, err
	}
	fmt.Fprintf(w, "%s written at %dh for the scan of %s: %s, spends %s\n", r.Name, h,
		time.Unix(scan.Time, 0).In(pacific).Format("15:04"), r.Record, money(r.Spent))
	return 0, nil
}

// notify sends a desktop notification; best effort.
func notify(title, body string) {
	cmd := exec.Command("notify-send", "--app-name=wow-trade", title, body)
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "notify-send: %v %s\n", err, strings.TrimSpace(string(out)))
	}
}
