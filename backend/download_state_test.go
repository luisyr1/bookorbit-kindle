package main

import (
	"os"
	"testing"
)

func TestFailedDownloadRegistration(t *testing.T) {
	s := NewStateStore(t.TempDir(), t.TempDir())
	// A directory at the JSON path makes the final rename fail.
	if err := os.Mkdir(s.statePath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := s.PutLocalBook(&LocalBook{FileID: 1}); err == nil {
		t.Fatal("expected write error")
	}
	if _, ok := s.GetLocalBook(1); ok {
		t.Fatal("failed download reported as available")
	}
}

func TestDeletedDownloadStatus(t *testing.T) {
	s := NewStateStore(t.TempDir(), t.TempDir())
	s.SetDownloadStatus(&DownloadStatus{FileID: 1, Percent: 100})
	if err := s.PutLocalBook(&LocalBook{FileID: 1, FilePath: s.BookFilePath(1, 1, "pdf")}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLocalBook(1); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.GetDownloadStatus(1); ok {
		t.Fatal("deleted download still reports done")
	}
}
