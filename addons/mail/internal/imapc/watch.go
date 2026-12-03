// SPDX-License-Identifier: MIT
package imapc

import (
	"context"
	"errors"
	"slices"

	"github.com/emersion/go-imap/v2"
)

// snippetBytes is how much of each text part a new message is read with: the
// start is enough for a snippet.
const snippetBytes = 4 << 10

// Position is where a folder is: the UIDs of one UIDVALIDITY only grow, and
// the next message gets at least UIDNext.
type Position struct {
	UIDValidity, UIDNext uint32
}

// Position opens a folder read-only and says where it is.
func (s *Session) Position(ctx context.Context, folder string) (Position, error) {
	if err := s.check(folder); err != nil {
		return Position{}, err
	}
	data, err := s.c.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return Position{}, mapErr(ctx, err, ErrServer)
	}
	next := uint32(data.UIDNext)
	if next == 0 {
		// IMAP4rev1 lets a server leave UIDNEXT out. Without a start the
		// first poll would report the whole folder.
		if next, err = s.afterNewest(ctx, data.NumMessages); err != nil {
			return Position{}, err
		}
	}
	return Position{UIDValidity: data.UIDValidity, UIDNext: next}, nil
}

// afterNewest is the UID after the newest message of the open folder, which
// holds count messages.
func (s *Session) afterNewest(ctx context.Context, count uint32) (uint32, error) {
	if count == 0 {
		return 1, nil
	}
	uids, err := s.NewUIDs(ctx, 1)
	if err != nil || len(uids) == 0 {
		return 1, err
	}
	return uids[len(uids)-1] + 1, nil
}

// NewUIDs lists, oldest first, the UIDs of the folder Position opened that are
// from or higher.
func (s *Session) NewUIDs(ctx context.Context, from uint32) ([]uint32, error) {
	var set imap.UIDSet
	set.AddRange(imap.UID(from), 0) // from:*
	data, err := s.c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{set}}, nil).Wait()
	if err != nil {
		return nil, mapErr(ctx, err, ErrServer)
	}
	var out []uint32
	for _, u := range data.AllUIDs() {
		// "from:*" also holds the last message when it is lower than from.
		if uint32(u) >= from {
			out = append(out, uint32(u))
		}
	}
	slices.Sort(out)
	return out, nil
}

// Peek reads the headers, the start of the text and the attachment list of a
// message of the folder Position opened. The flags stay as they are.
func (s *Session) Peek(ctx context.Context, uid uint32) (Message, bool, error) {
	m, err := s.get(ctx, uid, snippetBytes)
	if errors.Is(err, ErrNoMessage) {
		return Message{}, false, nil // removed since the search
	}
	return m, err == nil, err
}
