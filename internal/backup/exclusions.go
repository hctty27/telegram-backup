package backup

import "strings"

// ExclusionKey keeps a photo exclusion stable if Telegram changes the selected
// downloadable size variant. Documents retain their exact source attachment ID.
func ExclusionKey(key string) string {
	if strings.HasPrefix(key, "photo:") {
		if index := strings.LastIndex(key, ":"); index >= len("photo:") {
			return key[:index+1]
		}
	}
	return key
}
