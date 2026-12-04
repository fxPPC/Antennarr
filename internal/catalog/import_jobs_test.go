package catalog

import "testing"

func TestInterruptedImportsAreNotLeftRunning(t *testing.T) {
	root := t.TempDir()
	s, e := Open(root)
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.StartImportJob()
	if e != nil {
		t.Fatal(e)
	}
	b, _ := s.StartImportJob()
	if e = s.FinishImportJob(b, "imported", 12, "done"); e != nil {
		t.Fatal(e)
	}
	const submission = "https://source.example/list?token=fixture"
	queued, e := s.CreateImportJob("autofeed", "queued", "retry-fixture", submission)
	if e != nil {
		t.Fatal(e)
	}
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	n, e := s.RecoverImportJobs()
	if e != nil || n != 2 {
		t.Fatal(n, e)
	}
	replay, found, e := s.FindImportReplay("retry-fixture", submission)
	if e != nil || !found || replay.State != "interrupted" || replay.Origin != "autofeed" || replay.ID != queued.ID {
		t.Fatalf("interrupted replay: %#v found=%v error=%v", replay, found, e)
	}
	var state string
	var processed int
	s.DB.QueryRow("SELECT state FROM import_jobs WHERE id=?", a).Scan(&state)
	if state != "interrupted" {
		t.Fatal(state)
	}
	s.DB.QueryRow("SELECT processed FROM import_jobs WHERE id=?", b).Scan(&processed)
	if processed != 12 {
		t.Fatal("completed import changed")
	}
	n, e = s.RecoverImportJobs()
	if e != nil || n != 0 {
		t.Fatal("recovery not idempotent", n, e)
	}
}

func TestImportHistoryManyPagesAndLegacyRows(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.DB.Exec(`INSERT INTO import_jobs(started,state,processed,summary)
		VALUES(1,'imported',50,'{"accounts_added":40,"accounts_existing":10,"pages":1}')`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 24; i++ {
		j, err := s.CreateImportJob("manual", "running", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveImportResult(j.ID, "failed", 0, "Source unavailable", ImportResult{FailedItems: 1}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.ImportHistory(0)
	if err != nil || page.Total != 25 || !page.HasNext || len(page.Items) != importPageSize || page.Items[0].ID != 25 {
		t.Fatalf("first page: %#v, %v", page, err)
	}
	page, err = s.ImportHistory(importPageSize)
	if err != nil || page.HasNext || len(page.Items) != 5 {
		t.Fatalf("last page: %#v, %v", page, err)
	}
	legacy := page.Items[4]
	if legacy.ID != 1 || legacy.AccountsAdded != 40 || legacy.AccountsExisting != 10 || legacy.Origin != "manual" || legacy.Pages != 1 {
		t.Fatalf("legacy receipt: %#v", legacy)
	}
}
