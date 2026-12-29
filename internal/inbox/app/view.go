package app

import (
	"context"
	"log/slog"
	"slices"
	"time"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// TurnImageView is one image attachment of a queued inbox turn. QuotedRef
// is the attachment:/ reference of the image it quotes, none for an
// upload.
type TurnImageView struct {
	Key       string `json:"key,omitempty"`
	FileID    string `json:"file_id,omitempty"`
	URL       string `json:"url,omitempty"`
	Data      string `json:"data,omitempty"`
	MIMEType  string `json:"mime_type,omitempty"`
	Size      int64  `json:"size,omitzero"`
	QuotedRef string `json:"quoted_ref,omitempty"`
}

// TurnFileView is one non-image file attachment of a queued inbox turn.
type TurnFileView struct {
	Key      string `json:"key,omitempty"`
	FileID   string `json:"file_id,omitempty"`
	Name     string `json:"name,omitempty"`
	MIMEType string `json:"mime_type,omitempty"`
	Size     int64  `json:"size,omitzero"`
}

// TurnMessageView is the user message of a queued inbox turn.
type TurnMessageView struct {
	Text      string            `json:"text"`
	Images    []TurnImageView   `json:"images,omitempty"`
	Files     []TurnFileView    `json:"files,omitempty"`
	PartOrder []domain.PartKind `json:"part_order,omitempty"`
}

// TurnView is the canonical HTTP representation of a queued or settled inbox
// turn, shared by GET /branches/{id}/inbox, PATCH /inbox/{item}/delivery, and
// queued POST /branches/{id}/messages responses.
type TurnView struct {
	Item        string              `json:"item"`
	Branch      kernel.BranchID     `json:"branch"`
	Seq         int64               `json:"seq"`
	Deliver     string              `json:"deliver"`
	Status      string              `json:"status"`
	Key         string              `json:"key,omitempty"`
	MessageID   string              `json:"message_id,omitempty"`
	Message     TurnMessageView     `json:"message"`
	QueuedAt    time.Time           `json:"queued_at,omitzero"`
	Model       string              `json:"model,omitempty"`
	ImageParams *kernel.ImageParams `json:"image_params,omitempty"`
	// Isolated turns run alone after the current run; their delivery never changes.
	Isolated bool `json:"isolated,omitempty"`
}

// TurnStatus is the client-facing status string of an inbox item state.
func TurnStatus(st domain.ItemState) string {
	switch st {
	case domain.StateClaimed:
		return "delivered"
	case domain.StateWithdrawn:
		return "withdrawn"
	default:
		return "queued"
	}
}

// TurnViewOf formats it into the canonical TurnView, signing stored image keys
// through files when provided.
func TurnViewOf(ctx context.Context, files *filesapp.Keys, owner kernel.OwnerID, it domain.Item) TurnView {
	c := it.Content()
	var msgID string
	if it.State() == domain.StateClaimed && it.Seq() > 0 {
		msgID = StreamMessageID(it)
	}
	images := signTurnImages(ctx, files, owner, c)
	var turnFiles []TurnFileView
	var partOrder []domain.PartKind
	if it.Kind() == domain.Turn {
		turnFiles = turnFileViews(c.Attachments)
		if len(images) > 0 && len(turnFiles) > 0 && len(turnFiles) == len(c.Attachments) && c.HasValidPartOrder() {
			partOrder = slices.Clone(c.PartOrder)
		}
	}
	return TurnView{
		Item:      string(it.ID()),
		Branch:    it.Branch(),
		Seq:       int64(it.Seq()),
		Deliver:   string(it.Delivery()),
		Status:    TurnStatus(it.State()),
		Key:       string(it.Key()),
		MessageID: msgID,
		Message: TurnMessageView{
			Text:      c.Text,
			Images:    images,
			Files:     turnFiles,
			PartOrder: partOrder,
		},
		QueuedAt:    it.QueuedAt(),
		Model:       c.Model,
		ImageParams: c.ImageParams,
		Isolated:    c.Isolated,
	}
}

func turnFileViews(atts []domain.Attachment) []TurnFileView {
	var out []TurnFileView
	for _, a := range atts {
		if a.Internal {
			continue
		}
		out = append(out, TurnFileView{
			Key:      a.Key,
			FileID:   a.FileID,
			Name:     a.Name,
			MIMEType: a.Mime,
			Size:     a.Size,
		})
	}
	return out
}

func signTurnImages(ctx context.Context, files *filesapp.Keys, owner kernel.OwnerID, c domain.Content) []TurnImageView {
	if len(c.Files) == 0 {
		return nil
	}
	out := make([]TurnImageView, 0, len(c.Files))
	for i, f := range c.Files {
		meta := c.ImageMetaAt(i)
		mime, key, data, ok := domain.ParseFile(f)
		if !ok {
			out = append(out, TurnImageView{Key: f, FileID: meta.FileID, Size: meta.Size})
			continue
		}
		if data != "" {
			out = append(out, TurnImageView{Data: data, FileID: meta.FileID, MIMEType: mime, Size: meta.Size})
			continue
		}
		img := TurnImageView{
			Key:       key,
			FileID:    meta.FileID,
			MIMEType:  mime,
			Size:      meta.Size,
			QuotedRef: c.Quoted.At(i).Format(),
		}
		if files != nil && key != "" {
			signed, err := files.Sign(ctx, owner, key)
			if err != nil {
				slog.WarnContext(ctx, "inbox/app: sign turn image", "key", key, "err", err)
			} else {
				img.URL = signed.URL
			}
		}
		out = append(out, img)
	}
	return out
}
