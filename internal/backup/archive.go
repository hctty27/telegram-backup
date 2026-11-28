package backup

import (
 "context"
 "fmt"
 "strings"
 "time"

 tgservice "github.com/hctty27/telegram-backup/internal/telegram"
 "github.com/jackc/pgx/v5"
)

// Only archive path components are derived from mutable display names.
// Preserve the identity suffix and replace path separators, control characters
// and colons rather than allowing names to create extra directories.
func archiveLabel(name, fallback string) string {
 name = strings.Map(func(r rune) rune {
  if r < 32 || r == 127 || strings.ContainsRune(":/\\", r) { return '_' }
  return r
 }, name)
 name = strings.Trim(name, " .")
 runes := []rune(name)
 if len(runes) > 70 { name = strings.Trim(string(runes[:70]), " .") }
 if name == "" { return fallback }
 return name
}

func archiveIdentity(m tgservice.Media) string {
 if m.GroupedID != 0 { return fmt.Sprintf("album_%d", m.GroupedID) }
 return fmt.Sprintf("msg_%d", m.MessageID)
}

func archiveDateDirectory(m tgservice.Media) string {
 // A fixed UTC+8 offset avoids dependence on the host timezone.
 sent := m.Date.In(time.FixedZone("UTC+8", 8*60*60))
 return sent.Format("2006-01-02/150405") + "_" + archiveIdentity(m)
}

// History and live ingestion both hold the chat/policy lock. Persist the
// first directory selected for each account, chat and group in this same
// transaction. A later album member may arrive out of order or across midnight.
func archiveDirectory(ctx context.Context, tx pgx.Tx, chatID, account int64, kind string, peerID int64, m tgservice.Media) (string, error) {
 var directory string
 identity := archiveIdentity(m)
 err := tx.QueryRow(ctx, "SELECT directory FROM message_archive_groups WHERE chat_id=$1 AND group_key=$2", chatID, identity).Scan(&directory)
 if err == nil { return directory, nil }
 if err != pgx.ErrNoRows { return "", err }

 var accountName, chatName, accountFolder, chatFolder string
 if err = tx.QueryRow(ctx, "SELECT display_name,coalesce(archive_folder,'') FROM telegram_accounts WHERE id=$1", account).Scan(&accountName, &accountFolder); err != nil { return "", err }
 if accountFolder == "" {
  candidate := fmt.Sprintf("%s_%d", archiveLabel(accountName, "account"), account)
  if err = tx.QueryRow(ctx, "UPDATE telegram_accounts SET archive_folder=coalesce(archive_folder,$2) WHERE id=$1 RETURNING archive_folder", account, candidate).Scan(&accountFolder); err != nil { return "", err }
 }
 if err = tx.QueryRow(ctx, "SELECT title,coalesce(archive_folder,'') FROM telegram_chats WHERE id=$1", chatID).Scan(&chatName, &chatFolder); err != nil { return "", err }
 if chatFolder == "" {
  candidate := fmt.Sprintf("%s_%s-%d", archiveLabel(chatName, kind), kind, peerID)
  if err = tx.QueryRow(ctx, "UPDATE telegram_chats SET archive_folder=coalesce(archive_folder,$2) WHERE id=$1 RETURNING archive_folder", chatID, candidate).Scan(&chatFolder); err != nil { return "", err }
 }
 directory = fmt.Sprintf("TelegramBackup/%s/%s/%s", accountFolder, chatFolder, archiveDateDirectory(m))
 err = tx.QueryRow(ctx, `INSERT INTO message_archive_groups(chat_id,group_key,directory) VALUES($1,$2,$3)
  ON CONFLICT(chat_id,group_key) DO UPDATE SET directory=message_archive_groups.directory RETURNING directory`, chatID, identity, directory).Scan(&directory)
 return directory, err
}
