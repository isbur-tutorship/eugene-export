package telegram

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"

	"github.com/isbur-tutorship/eugene-export/internal/history"
	"github.com/isbur-tutorship/eugene-export/internal/peer"
)

type historyClient interface {
	MessagesGetHistory(ctx context.Context, request *tg.MessagesGetHistoryRequest) (tg.MessagesMessagesClass, error)
	MessagesGetReplies(ctx context.Context, request *tg.MessagesGetRepliesRequest) (tg.MessagesMessagesClass, error)
}

// historyPager reads one page with messages.getHistory, or messages.getReplies
// when a forum topic is configured. It does not search by hashtag.
type historyPager struct {
	rpc      historyClient
	files    downloader.Client
	peer     tg.InputPeerClass
	chatID   int64
	topic    int
	kind     peer.Kind
	bareID   int64
	selfID   int64
	selfName string
	maxFlood time.Duration
}

func (p *historyPager) Page(ctx context.Context, offsetID int, limit int) ([]history.Item, error) {
	callCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var res tg.MessagesMessagesClass
	err := retryFlood(callCtx, p.maxFlood, func() error {
		var callErr error
		if p.topic > 0 {
			res, callErr = p.rpc.MessagesGetReplies(callCtx, &tg.MessagesGetRepliesRequest{
				Peer:     p.peer,
				MsgID:    p.topic,
				OffsetID: offsetID,
				Limit:    limit,
			})
			return callErr
		}
		res, callErr = p.rpc.MessagesGetHistory(callCtx, &tg.MessagesGetHistoryRequest{
			Peer:     p.peer,
			OffsetID: offsetID,
			Limit:    limit,
		})
		return callErr
	})
	if err != nil {
		return nil, err
	}
	modified, ok := res.AsModified()
	if !ok {
		return nil, fmt.Errorf("история: пустой ответ")
	}
	names := userNames(modified.GetUsers())
	if p.selfID != 0 && names[p.selfID] == "" && p.selfName != "" {
		names[p.selfID] = p.selfName
	}
	var items []history.Item
	for _, msg := range modified.GetMessages() {
		item, ok := p.mapMessage(msg, names)
		if ok {
			items = append(items, item)
		}
	}
	return items, nil
}

func (p *historyPager) mapMessage(msg tg.MessageClass, names map[int64]string) (history.Item, bool) {
	switch m := msg.(type) {
	case *tg.Message:
		if m.ID <= 0 {
			return history.Item{}, false
		}
		authorID, authorName := p.author(m.FromID, m.Out, names)
		if post, ok := m.GetPostAuthor(); ok && authorName == "" {
			authorName = post
		}
		item := history.Item{
			ChatID: p.chatID, MessageID: int64(m.ID), DateUnix: int64(m.Date),
			AuthorID: authorID, AuthorName: authorName, Text: m.Message, Kind: "message",
		}
		if id, ok := m.GetGroupedID(); ok && id != 0 {
			item.GroupedID = &id
		}
		if reply, ok := m.GetReplyTo(); ok {
			if header, ok := reply.(*tg.MessageReplyHeader); ok {
				if replyID, ok := header.GetReplyToMsgID(); ok && replyID > 0 {
					v := int64(replyID)
					item.ReplyToMessageID = &v
				}
			}
		}
		if media, ok := m.GetMedia(); ok {
			item.Attachments = p.mapMedia(media)
		}
		return item, true
	case *tg.MessageService:
		if m.ID <= 0 {
			return history.Item{}, false
		}
		authorID, authorName := p.author(m.FromID, m.Out, names)
		action := ""
		if m.Action != nil {
			action = strings.TrimPrefix(fmt.Sprintf("%T", m.Action), "*tg.MessageAction")
		}
		return history.Item{
			ChatID: p.chatID, MessageID: int64(m.ID), DateUnix: int64(m.Date),
			AuthorID: authorID, AuthorName: authorName, Kind: "service", ServiceAction: action,
		}, true
	case *tg.MessageEmpty:
		if m.ID <= 0 {
			return history.Item{}, false
		}
		return history.Item{ChatID: p.chatID, MessageID: int64(m.ID), Kind: "empty"}, true
	default:
		return history.Item{}, false
	}
}

func (p *historyPager) author(from tg.PeerClass, out bool, names map[int64]string) (int64, string) {
	if from != nil {
		id := numericPeerID(from)
		if id != 0 {
			return id, names[id]
		}
	}
	if out && p.selfID != 0 {
		name := names[p.selfID]
		if name == "" {
			name = p.selfName
		}
		return p.selfID, name
	}
	if p.kind == peer.KindUser && p.bareID != 0 {
		return p.bareID, names[p.bareID]
	}
	return 0, ""
}

func (p *historyPager) mapMedia(media tg.MessageMediaClass) []history.Attachment {
	switch m := media.(type) {
	case *tg.MessageMediaPhoto:
		photo, ok := m.GetPhoto()
		if !ok || photo == nil {
			return []history.Attachment{{Kind: "photo", Absent: true, AbsentReason: "empty"}}
		}
		switch pic := photo.(type) {
		case *tg.Photo:
			choice := choosePhotoSize(pic.Sizes)
			att := history.Attachment{
				Kind: "photo", Image: true, Mime: "image/jpeg",
				FileName: fmt.Sprintf("photo_%d.jpg", pic.ID),
				Width:    choice.Width, Height: choice.Height,
				Thumb: choice.Thumb, ThumbMime: choice.ThumbMime,
			}
			sizeType := choice.SizeType
			thumb, thumbMime := choice.Thumb, choice.ThumbMime
			att.Load = func(ctx context.Context) (history.Blob, error) {
				return downloadPhoto(ctx, p.files, pic, sizeType, thumb, thumbMime)
			}
			return []history.Attachment{att}
		default:
			return []history.Attachment{{Kind: "photo", Absent: true, AbsentReason: "empty"}}
		}
	case *tg.MessageMediaDocument:
		docClass, ok := m.GetDocument()
		if !ok || docClass == nil {
			return []history.Attachment{{Kind: "document", Absent: true, AbsentReason: "empty"}}
		}
		doc, ok := docClass.(*tg.Document)
		if !ok {
			return []history.Attachment{{Kind: "document", Absent: true, AbsentReason: "empty"}}
		}
		return []history.Attachment{p.documentAttachment(doc)}
	default:
		kind := strings.TrimPrefix(fmt.Sprintf("%T", media), "*tg.MessageMedia")
		if kind == "" || kind == "Empty" {
			return nil
		}
		return []history.Attachment{{Kind: strings.ToLower(kind), FileName: kind}}
	}
}

func (p *historyPager) documentAttachment(doc *tg.Document) history.Attachment {
	name := ""
	kind := "document"
	width, height := 0, 0
	sticker := false
	for _, attr := range doc.Attributes {
		switch a := attr.(type) {
		case *tg.DocumentAttributeFilename:
			name = a.FileName
		case *tg.DocumentAttributeSticker:
			sticker = true
			kind = "sticker"
		case *tg.DocumentAttributeAudio:
			if a.GetVoice() {
				kind = "voice"
			} else if kind == "document" {
				kind = "audio"
			}
		case *tg.DocumentAttributeVideo:
			if kind == "document" {
				kind = "video"
			}
			width, height = a.W, a.H
		case *tg.DocumentAttributeAnimated:
			if kind == "document" {
				kind = "animation"
			}
		case *tg.DocumentAttributeImageSize:
			width, height = a.W, a.H
		}
	}
	if name == "" {
		name = fmt.Sprintf("file_%d", doc.ID)
	}
	thumbs, _ := doc.GetThumbs()
	choice := choosePhotoSize(thumbs)
	att := history.Attachment{
		Kind: kind, FileName: name, Mime: doc.MimeType, Size: doc.Size,
		Width: width, Height: height, Thumb: choice.Thumb, ThumbMime: choice.ThumbMime,
	}
	if sticker || !imageMime(doc.MimeType) {
		return att
	}
	att.Image = true
	att.Kind = "document"
	thumb, thumbMime := choice.Thumb, choice.ThumbMime
	att.Load = func(ctx context.Context) (history.Blob, error) {
		return downloadDocument(ctx, p.files, doc, doc.MimeType, thumb, thumbMime)
	}
	return att
}

func userNames(users []tg.UserClass) map[int64]string {
	names := map[int64]string{}
	for _, item := range users {
		user, ok := item.(*tg.User)
		if !ok {
			continue
		}
		names[user.ID] = displayUser(user)
	}
	return names
}

func displayUser(user *tg.User) string {
	if user == nil {
		return ""
	}
	first, _ := user.GetFirstName()
	last, _ := user.GetLastName()
	name := strings.TrimSpace(strings.TrimSpace(first) + " " + strings.TrimSpace(last))
	if name != "" {
		return name
	}
	if username, ok := user.GetUsername(); ok {
		return username
	}
	return ""
}

func numericPeerID(peer tg.PeerClass) int64 {
	switch p := peer.(type) {
	case *tg.PeerUser:
		return p.UserID
	case *tg.PeerChat:
		return p.ChatID
	case *tg.PeerChannel:
		return p.ChannelID
	default:
		return 0
	}
}
