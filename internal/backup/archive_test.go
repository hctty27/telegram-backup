package backup

import (
 "strings"
 "testing"
 "time"

 tgservice "github.com/hctty27/telegram-backup/internal/telegram"
)

func TestArchiveIdentity(t *testing.T) {
 m := tgservice.Media{MessageID: 42, GroupedID: -987, Date: time.Date(2026,11,28,16,0,1,0,time.UTC)}
 if got := archiveDateDirectory(m); got != "2026-11-29/000001_album_-987" { t.Fatal(got) }
 m.MessageID = 43
 if archiveIdentity(m) != "album_-987" { t.Fatal("album identity changed") }
 m.GroupedID = 0
 if archiveIdentity(m) != "msg_43" { t.Fatal("single message identity") }
}
func TestArchiveLabel(t *testing.T) {
 for _, input := range []string{"../a:b\\c\n", "..", " ", strings.Repeat("群", 100)} {
  got := archiveLabel(input,"fallback")
  if got == "" || got == "." || got == ".." || strings.ContainsAny(got,"/\\:\n") || len([]rune(got)) > 70 { t.Fatalf("unsafe label: %q",got) }
 }
}
