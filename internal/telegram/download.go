package telegram

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"

	"github.com/isbur-tutorship/eugene-export/internal/history"
)

func downloadPhoto(ctx context.Context, api downloader.Client, photo *tg.Photo, sizeType string, thumb []byte, thumbMime string) (history.Blob, error) {
	if api == nil {
		return history.Blob{}, fmt.Errorf("нет клиента для скачивания")
	}
	if sizeType == "" {
		return history.Blob{}, fmt.Errorf("у фото %d нет размера", photo.ID)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var buf bytes.Buffer
	_, err := downloader.NewDownloader().Download(api, &tg.InputPhotoFileLocation{
		ID:            photo.ID,
		AccessHash:    photo.AccessHash,
		FileReference: photo.FileReference,
		ThumbSize:     sizeType,
	}).Stream(ctx, &buf)
	if err != nil {
		return history.Blob{}, err
	}
	if buf.Len() == 0 {
		return history.Blob{}, fmt.Errorf("пустое фото %d", photo.ID)
	}
	return history.Blob{Bytes: buf.Bytes(), Mime: "image/jpeg", Thumb: thumb, ThumbMime: thumbMime}, nil
}

func downloadDocument(ctx context.Context, api downloader.Client, doc *tg.Document, mime string, thumb []byte, thumbMime string) (history.Blob, error) {
	if api == nil {
		return history.Blob{}, fmt.Errorf("нет клиента для скачивания")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var buf bytes.Buffer
	_, err := downloader.NewDownloader().Download(api, &tg.InputDocumentFileLocation{
		ID:            doc.ID,
		AccessHash:    doc.AccessHash,
		FileReference: doc.FileReference,
	}).Stream(ctx, &buf)
	if err != nil {
		return history.Blob{}, err
	}
	if buf.Len() == 0 {
		return history.Blob{}, fmt.Errorf("пустой документ %d", doc.ID)
	}
	if mime == "" {
		mime = doc.MimeType
	}
	if mime == "" {
		mime = "application/octet-stream"
	}
	return history.Blob{Bytes: buf.Bytes(), Mime: mime, Thumb: thumb, ThumbMime: thumbMime}, nil
}

type photoChoice struct {
	SizeType  string
	Width     int
	Height    int
	Thumb     []byte
	ThumbMime string
}

func choosePhotoSize(sizes []tg.PhotoSizeClass) photoChoice {
	var best photoChoice
	bestArea := -1
	for _, size := range sizes {
		switch s := size.(type) {
		case *tg.PhotoSize:
			area := s.W * s.H
			if area >= bestArea && s.Type != "" {
				bestArea = area
				best.SizeType = s.Type
				best.Width = s.W
				best.Height = s.H
			}
		case *tg.PhotoSizeProgressive:
			area := s.W * s.H
			if area >= bestArea && s.Type != "" {
				bestArea = area
				best.SizeType = s.Type
				best.Width = s.W
				best.Height = s.H
			}
		case *tg.PhotoCachedSize:
			if len(s.Bytes) > 0 && len(best.Thumb) == 0 {
				best.Thumb = s.Bytes
				best.ThumbMime = "image/jpeg"
			}
		case *tg.PhotoStrippedSize:
			if len(s.Bytes) > 0 && len(best.Thumb) == 0 {
				best.Thumb = s.Bytes
				best.ThumbMime = "application/x-tg-stripped-thumb"
			}
		}
	}
	return best
}

func imageMime(mime string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/")
}
