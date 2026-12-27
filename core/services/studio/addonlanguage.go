package studio

import (
	"context"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The language of an add-on tool call (contract.Request.Language) is the one
// the person reads. In the web UI it comes with the message the person sends
// (the X-LocalAI-Language header of the interface, else Accept-Language, see
// contract.RequestLanguage), and the service remembers it for the chat. A run
// that nobody started at that moment, such as a trigger, a job or a worker of
// an add-on, has no request, so it uses the language the same account last
// used in the web UI. A chat of a messaging app uses the language of its
// connection (languageOf), which also follows what the sender writes.
//
// The memory is per process: another frontend of a cluster, or a restart,
// forgets it, and then a call goes out with no language. That is a hint for
// words, never authority.

const (
	// uiLangTTL is how long a language is kept after the person last used it.
	uiLangTTL = 30 * 24 * time.Hour
	// uiLangMax bounds the memory; when it is full the oldest entries go.
	uiLangMax = 4096
)

type uiLangEntry struct {
	lang string
	at   time.Time
}

// uiLanguages is the language of the web UI of each chat and each account.
type uiLanguages struct {
	mu   sync.Mutex
	chat map[string]uiLangEntry
	user map[string]uiLangEntry
}

func (u *uiLanguages) put(m *map[string]uiLangEntry, key, lang string, now time.Time) {
	if *m == nil {
		*m = map[string]uiLangEntry{}
	}
	if _, known := (*m)[key]; !known && len(*m) >= uiLangMax {
		// Drop what expired, then the oldest entry, so that one account that
		// opens many chats cannot make the others forget their language.
		oldest, found := "", false
		var oldestAt time.Time
		for k, e := range *m {
			switch {
			case now.Sub(e.at) >= uiLangTTL:
				delete(*m, k)
			case !found || e.at.Before(oldestAt):
				oldest, oldestAt, found = k, e.at, true
			}
		}
		if len(*m) >= uiLangMax && found {
			delete(*m, oldest)
		}
	}
	(*m)[key] = uiLangEntry{lang: lang, at: now}
}

// note remembers the language of a message of the person. An empty or invalid
// tag changes nothing.
func (u *uiLanguages) note(user, chat, lang string, now time.Time) {
	l, ok := contract.CleanLanguage(lang)
	if !ok {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.put(&u.chat, chat, l, now)
	if user != "" {
		u.put(&u.user, user, l, now)
	}
}

// of returns the language of a chat, else of the account that owns it, else "".
func (u *uiLanguages) of(user string, chats []string, now time.Time) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, c := range chats {
		if e, ok := u.chat[c]; ok && c != "" && now.Sub(e.at) < uiLangTTL {
			return e.lang
		}
	}
	if e, ok := u.user[user]; ok && now.Sub(e.at) < uiLangTTL {
		return e.lang
	}
	return ""
}

// noteUILanguage remembers the language of the request that sends a message.
func (s *Service) noteUILanguage(ctx context.Context, user, chat string) {
	if l := contract.LanguageFrom(ctx); l != "" {
		s.uiLang.note(user, chat, l, s.now())
	}
}

// addonLanguage is the language an add-on tool call of rec carries: the one
// of the request when the call is made inside one, else the one of the chat.
func (s *Service) addonLanguage(ctx context.Context, rec session.ChatRecord) string {
	if l := contract.LanguageFrom(ctx); l != "" {
		return l
	}
	if rec.Origin == session.OriginConnector && s.connectors != nil {
		if l := s.connectors.toolLanguage(ctx, rec); l != "" {
			return l
		}
	}
	return s.uiLang.of(rec.Principal, []string{rec.ID, rec.ParentID}, s.now())
}
