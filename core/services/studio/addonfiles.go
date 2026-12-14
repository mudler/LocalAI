package studio

import (
	"context"
	"errors"
	"io"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The files of a message of an add-on on a connection. The host staged one
// copy of each for this connection. The copies that planFiles takes are this
// manager's: each goes after the text through the outbox and is deleted when
// that ends. The host deletes the others.

// planFiles says which files of a message the connection of b sends, and what
// becomes of each, in their order.
func (c *Connectors) planFiles(ctx context.Context, b connectors.Binding, fs []connectors.OutboundFile) (send []connectors.OutboundFile, results []contract.MessageFileResult) {
	if len(fs) == 0 {
		return nil, nil
	}
	l := c.FileLimits(ctx, b)
	var sum int64
	for _, f := range fs {
		mimeType, known := outboundType(f.Name)
		reason := ""
		switch {
		case !b.SendsFiles():
			reason = contract.FileReasonTurnedOff
		case l.SendDeclared <= 0 || l.Send.Bytes <= 0:
			reason = contract.FileReasonNoAbility
		case !known || !typeAllowed(l.SendTypes, mimeType):
			reason = contract.FileReasonType
		case f.Size <= 0:
			// Platforms refuse an empty file.
			reason = contract.FileReasonUnavailable
		case f.Size > l.Send.Bytes:
			reason = contract.FileReasonTooLarge
		case sum+f.Size > l.Send.Bytes*fileTurnFactor:
			reason = contract.FileReasonLimit
		default:
			// Last: it is the one check that reads from the storage.
			reason = c.checkStaged(ctx, f)
		}
		if reason != "" {
			results = append(results, contract.MessageFileResult{Name: f.Name, State: contract.MessageFileNamed, Reason: reason})
			continue
		}
		sum += f.Size
		f.MIME = mimeType
		send = append(send, f)
		results = append(results, contract.MessageFileResult{Name: f.Name, State: contract.MessageFileSending})
	}
	return send, results
}

// checkStaged reads the start of a copy: "" when it may go, else the reason.
func (c *Connectors) checkStaged(ctx context.Context, f connectors.OutboundFile) string {
	r, err := c.svc.d.Files.StreamStaged(ctx, f.Key)
	if err == nil {
		defer func() { _ = r.Close() }()
		read := &keepError{r: r}
		if isPage(read) {
			return contract.FileReasonType
		}
		// A read that stopped early looks like the end of a harmless file.
		err = read.err
	}
	if err != nil {
		c.log.Warn("studio: could not read a file of an add-on message", "error", err)
		return contract.FileReasonUnavailable
	}
	return ""
}

// keepError keeps the error that ended a read, which isPage does not tell.
type keepError struct {
	r   io.Reader
	err error
}

func (k *keepError) Read(p []byte) (int, error) {
	n, err := k.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		k.err = err
	}
	return n, err
}

// addFiles plans the files of the message p. It returns what goes after p: the
// line that names the files that stay, when p has no room for it, then the
// files.
func (c *Connectors) addFiles(ctx context.Context, b connectors.Binding, p *Post, fs []connectors.OutboundFile) (after []Post, results []contract.MessageFileResult) {
	send, results := c.planFiles(ctx, b, fs)
	var names []string
	for _, r := range results {
		if r.State == contract.MessageFileNamed {
			names = append(names, r.Name)
		}
	}
	if len(names) > 0 {
		line := c.voice(ctx, b, "", p.Chat).NotSent(names)
		if utf8.RuneCountInString(p.Text)+1+utf8.RuneCountInString(line) <= contract.MaxNotifyText {
			p.Text += "\n" + line
		} else {
			after = append(after, Post{Binding: p.Binding, Chat: p.Chat, Thread: p.Thread, Text: line})
		}
	}
	for _, f := range send {
		after = append(after, Post{Binding: p.Binding, Chat: p.Chat, Thread: p.Thread, File: &f, Done: func() { c.dropStaged(f.Key) }})
	}
	return after, results
}

// sendQueuedFile sends a file whose turn came. The connection, was as it was
// when the file was queued, is read again: it may be off now, take no files or
// belong to someone else, and then nothing goes. Any other failure is told to
// the chat, which was promised the file.
func (c *Connectors) sendQueuedFile(was connectors.Binding, it outItem) {
	// Close gives up the transfer that runs.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-c.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	f := *it.File
	notSent := func(err error) string {
		c.log.Warn("studio: could not send a file to a connector", "binding", was.ID, "kind", was.Kind, "error", err)
		return c.voice(ctx, was, "", it.Chat).T("file.send_fail", "name", f.Name, "reason", sendReason(err))
	}
	b, err := c.o.Store.GetBinding(ctx, it.Binding)
	if errors.Is(err, connectors.ErrNotFound) || (err == nil && (!b.Enabled || !b.SendsFiles() || b.Owner != was.Owner)) {
		c.log.Info("studio: a file of an add-on message is not sent, the connection no longer takes it", "binding", it.Binding)
		return
	}
	var token string
	if err == nil {
		token, err = c.openToken(ctx, b)
	}
	if err != nil {
		// The connection or its token cannot be read now, so the note goes
		// with what the file was queued with.
		c.say(was, it.token, it.Chat, it.Thread, notSent(err))
		return
	}
	start := time.Now()
	limit := c.FileLimits(ctx, b).Send
	err = c.sendBlob(ctx, b, token, it.Chat, it.Thread, f.Name, f.MIME, connectors.TransferContent{Key: f.Key, Size: f.Size})
	if err == nil {
		c.auditFile(b, "out", f.Size, "done", limit, time.Since(start))
		return
	}
	c.auditFile(b, "out", f.Size, "failed", limit, time.Since(start))
	if _, err := c.Post(ctx, Post{Binding: b.ID, Chat: it.Chat, Thread: it.Thread, Text: notSent(err), check: it.check}); err != nil {
		c.log.Warn("studio: could not say that a file was not sent", "binding", b.ID, "error", err)
	}
}

// dropStaged deletes a copy whose send is over. The sweep removes what stays.
func (c *Connectors) dropStaged(key string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.svc.d.Files.DeleteStaged(ctx, key); err != nil {
		c.log.Warn("studio: could not delete a staged file; the sweep removes it later", "error", err)
	}
}
