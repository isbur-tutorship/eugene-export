package exportimport

import (
	"strings"
	"testing"
)

func TestParseStringAndArrayText(t *testing.T) {
	doc, err := Parse([]byte(`{
	  "name": "lesson",
	  "type": "personal_chat",
	  "id": 424242,
	  "messages": [
	    {
	      "id": 1,
	      "type": "message",
	      "date": "2026-01-02T03:04:05",
	      "date_unixtime": "1767323045",
	      "from": "Tutor",
	      "from_id": "user7",
	      "text": "hello"
	    },
	    {
	      "id": 2,
	      "type": "message",
	      "date_unixtime": 1767323105,
	      "from": "Tutor",
	      "from_id": "user7",
	      "reply_to_message_id": 1,
	      "text": ["see ", {"type": "link", "text": "https://example.com/a"}]
	    }
	  ]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if doc.ChatID != 424242 || doc.Type != "personal_chat" || len(doc.Messages) != 2 {
		t.Fatalf("%+v", doc)
	}
	if doc.Messages[0].Text != "hello" || doc.Messages[0].AuthorID != 7 || doc.Messages[0].AuthorName != "Tutor" {
		t.Fatalf("string text %+v", doc.Messages[0])
	}
	if doc.Messages[0].DateUnix != 1767323045 {
		t.Fatalf("unix %d", doc.Messages[0].DateUnix)
	}
	if doc.Messages[1].Text != "see https://example.com/a" {
		t.Fatalf("array text %q", doc.Messages[1].Text)
	}
	if doc.Messages[1].ReplyToMessageID == nil || *doc.Messages[1].ReplyToMessageID != 1 {
		t.Fatalf("reply %+v", doc.Messages[1].ReplyToMessageID)
	}
}

func TestParseMissingMediaMarker(t *testing.T) {
	doc, err := Parse([]byte(`{
	  "name": "lesson",
	  "type": "personal_chat",
	  "id": 424242,
	  "messages": [
	    {
	      "id": 4,
	      "type": "message",
	      "date_unixtime": "100",
	      "from": "Tutor",
	      "from_id": "user7",
	      "file": "(File not included. Change data exporting settings to download.)",
	      "file_name": "AnimatedSticker.tgs",
	      "media_type": "sticker",
	      "mime_type": "application/x-tgsticker",
	      "thumbnail": "(File not included. Change data exporting settings to download.)",
	      "text": ""
	    }
	  ]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	msg := doc.Messages[0]
	if msg.Text != "" || len(msg.Attachments) != 1 {
		t.Fatalf("%+v", msg)
	}
	att := msg.Attachments[0]
	if !att.Absent || att.AbsentReason != ReasonNotIncluded {
		t.Fatalf("%+v", att)
	}
	if att.Kind != "sticker" || att.FileName != "AnimatedSticker.tgs" || att.Mime != "application/x-tgsticker" {
		t.Fatalf("%+v", att)
	}
	if att.RelativePath != "" || att.Image {
		t.Fatalf("marker was treated as a path: %+v", att)
	}
	if strings.Contains(att.FileName, "File not included") {
		t.Fatal(att.FileName)
	}
}

func TestJoinTextPlainString(t *testing.T) {
	got, err := joinText([]byte(`"Сложение дробей"`))
	if err != nil || got != "Сложение дробей" {
		t.Fatalf("%q %v", got, err)
	}
	got, err = joinText([]byte(`["ГДЗ:\n", {"type":"text_link","text":"https://example.com","href":"https://example.com"}]`))
	if err != nil || got != "ГДЗ:\nhttps://example.com" {
		t.Fatalf("%q %v", got, err)
	}
	got, err = joinText(nil)
	if err != nil || got != "" {
		t.Fatalf("empty %q %v", got, err)
	}
}
