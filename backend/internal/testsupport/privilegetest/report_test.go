package privilegetest

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const reportRunID = "f47ac10b-58cc-4372-a567-0e02b2c3d479"

func eventsFor(action string) string {
	var b strings.Builder
	for _, scenario := range RequiredScenarios() {
		b.WriteString(`{"Action":"run","Test":"` + scenario.GoTestName + `"}` + "\n")
		b.WriteString(`{"Action":"` + action + `","Test":"` + scenario.GoTestName + `","Elapsed":0.01}` + "\n")
	}
	return b.String()
}
func reportIdentities() []string {
	return []string{"formo3d_migrator", "formo3d_api", "formo3d_payment_api", "formo3d_webhook_ingress", "formo3d_payment_worker", "formo3d_email_worker", "formo3d_integration_test"}
}

func TestRunReportGORequiresEveryMandatoryScenarioPass(t *testing.T) {
	now := time.Now().UTC()
	report, err := BuildRunReport(reportRunID, now, now.Add(time.Second), strings.NewReader(eventsFor("pass")), nil, "17.6", 31, false, true, reportIdentities())
	if err != nil {
		t.Fatal(err)
	}
	if report.Result != "GO" || report.Pass != len(RequiredScenarios()) || report.Fail+report.Skip+report.Blocked != 0 {
		t.Fatalf("all passing mandatory scenarios did not produce GO: %#v", report)
	}
}

func TestRunReportSKIPIsNotApproval(t *testing.T) {
	text := strings.Replace(eventsFor("pass"), `"Action":"pass","Test":"TestRuntimePrivilegeMatrixPostgreSQL"`, `"Action":"skip","Test":"TestRuntimePrivilegeMatrixPostgreSQL"`, 1)
	report, err := BuildRunReport(reportRunID, time.Now(), time.Now().Add(time.Second), strings.NewReader(text), nil, "17.6", 31, false, true, reportIdentities())
	if err != nil {
		t.Fatal(err)
	}
	if report.Result != "NO-GO" || report.Skip != 1 || report.Pass != len(RequiredScenarios())-1 {
		t.Fatalf("mandatory skip was accepted: %#v", report)
	}
}

func TestRunReportUnexecutedScenarioIsBlocked(t *testing.T) {
	text := strings.Replace(eventsFor("pass"), `{"Action":"run","Test":"TestEmailWorkerClaimsAndCompletesOutboxPostgreSQL"}`+"\n"+`{"Action":"pass","Test":"TestEmailWorkerClaimsAndCompletesOutboxPostgreSQL","Elapsed":0.01}`+"\n", "", 1)
	report, err := BuildRunReport(reportRunID, time.Now(), time.Now().Add(time.Second), strings.NewReader(text), nil, "17.6", 31, false, true, reportIdentities())
	if err != nil {
		t.Fatal(err)
	}
	if report.Result != "NO-GO" || report.Blocked != 1 {
		t.Fatalf("unexecuted scenario not blocked: %#v", report)
	}
}

func TestRunReportChildSkipAndFailureOverrideParentPass(t *testing.T) {
	required := RequiredScenarios()
	name := required[0].GoTestName
	for _, terminal := range []string{"skip", "fail"} {
		stream := `{"Action":"run","Test":"` + name + `"}` + "\n"
		stream += `{"Action":"run","Test":"` + name + `/case"}` + "\n"
		stream += `{"Action":"` + terminal + `","Test":"` + name + `/case"}` + "\n"
		stream += `{"Action":"pass","Test":"` + name + `"}` + "\n"
		for _, s := range required[1:] {
			stream += `{"Action":"run","Test":"` + s.GoTestName + `"}` + "\n" + `{"Action":"pass","Test":"` + s.GoTestName + `"}` + "\n"
		}
		report, err := BuildRunReport(reportRunID, time.Now(), time.Now().Add(time.Second), strings.NewReader(stream), nil, "17.6", 31, false, true, reportIdentities())
		if err != nil {
			t.Fatal(err)
		}
		if report.Result != "NO-GO" {
			t.Fatalf("child %s was hidden by parent pass", terminal)
		}
		// The real first-admin journey is deliberately shared by the login/MFA
		// and reauthentication acceptance rows, so its terminal result applies
		// to both rows.
		if terminal == "skip" && report.Skip != 2 || terminal == "fail" && report.Fail != 2 {
			t.Fatalf("child status was not retained: %#v", report)
		}
	}
}

func TestScenarioRegistryAllowsOnlyReviewedSharedAdminJourney(t *testing.T) {
	if err := validateScenarioRegistry(); err != nil {
		t.Fatalf("reviewed admin scenario sharing rejected: %v", err)
	}
	original := requiredScenarios[2].GoTestName
	requiredScenarios[2].GoTestName = requiredScenarios[0].GoTestName
	defer func() { requiredScenarios[2].GoTestName = original }()
	if err := validateScenarioRegistry(); err == nil {
		t.Fatal("unrelated mandatory scenario was allowed to piggyback an existing test")
	}
}

func TestRunReportProcessFailureCannotProduceGO(t *testing.T) {
	report, err := BuildRunReport(reportRunID, time.Now(), time.Now().Add(time.Second), strings.NewReader(eventsFor("pass")), errors.New("process failed"), "17.6", 31, false, true, reportIdentities())
	if err != nil {
		t.Fatal(err)
	}
	if report.Result != "NO-GO" || report.Pass != 0 || report.Fail != len(RequiredScenarios()) {
		t.Fatalf("nonzero go test exit was accepted: %#v", report)
	}
}

func TestRunReportRequiresCleanMigrationAndValidatedIdentities(t *testing.T) {
	for _, tc := range []struct {
		name             string
		dirty, validated bool
		migration        int64
		version          string
	}{
		{name: "dirty", dirty: true, validated: true, migration: 31, version: "17.6"},
		{name: "identities-unvalidated", validated: false, migration: 31, version: "17.6"},
		{name: "migration-version", validated: true, migration: 30, version: "17.6"},
		{name: "postgres-version", validated: true, migration: 31, version: "17.5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report, err := BuildRunReport(reportRunID, time.Now(), time.Now().Add(time.Second), strings.NewReader(eventsFor("pass")), nil, tc.version, tc.migration, tc.dirty, tc.validated, reportIdentities())
			if err != nil {
				t.Fatal(err)
			}
			if report.Result != "NO-GO" {
				t.Fatalf("unsafe environment metadata allowed GO: %#v", report)
			}
		})
	}
}

func TestReportWriterRefusesOverwriteAndUnapprovedIdentityLabels(t *testing.T) {
	now := time.Now().UTC()
	report, err := BuildRunReport(reportRunID, now, now.Add(time.Second), strings.NewReader(eventsFor("pass")), nil, "17.6", 31, false, true, reportIdentities())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "report.json")
	if err := WriteReport(path, report); err != nil {
		t.Fatal(err)
	}
	if err := WriteReport(path, report); err == nil {
		t.Fatal("existing report was overwritten")
	}
	report.Identities = []string{"password=secret"}
	if err := WriteReport(filepath.Join(t.TempDir(), "bad.json"), report); err == nil {
		t.Fatal("unapproved identity/secret label accepted")
	}
}

func TestRunReportNeverCopiesRawTestOutput(t *testing.T) {
	secret := "must-not-leak-dsn-password"
	stream := eventsFor("pass") + `{"Action":"output","Test":"TestRuntimePrivilegeMatrixPostgreSQL","Output":"` + secret + `"}` + "\n"
	report, err := BuildRunReport(reportRunID, time.Now(), time.Now().Add(time.Second), strings.NewReader(stream), nil, "17.6", 31, false, true, reportIdentities())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmtReport(report), secret) {
		t.Fatal("raw test output leaked into report")
	}
}

func fmtReport(report RunReport) string { b, _ := json.Marshal(report); return string(b) }

func TestScenarioStatusIsClosedSet(t *testing.T) {
	for _, value := range []string{"pass", "FAIL", " skip ", "BLOCKED"} {
		if _, err := ScenarioStatus(value); err != nil {
			t.Fatalf("valid status %q rejected", value)
		}
	}
	for _, value := range []string{"", "SUCCESS", "WARN", "PASS; DROP"} {
		if _, err := ScenarioStatus(value); err == nil {
			t.Fatalf("unknown status %q accepted", value)
		}
	}
}
