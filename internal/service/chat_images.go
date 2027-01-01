package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	"github.com/google/uuid"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	_ "golang.org/x/image/webp"
)

const MaxChatBody = 15 << 20

func readChatImages(images []string) ([]db.ChatImage, error) {
	if len(images) > 5 {
		return nil, domain.Invalid("images", "Attach up to five images")
	}
	var out []db.ChatImage
	total := 0
	for n, src := range images {
		header, data, _ := strings.Cut(src, ",")
		mime := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
		b, err := base64.StdEncoding.DecodeString(data)
		total += len(b)
		if total > 10<<20 {
			return nil, domain.Invalid("images", "Images must total 10 MB or less")
		}
		cfg, format, configErr := image.DecodeConfig(bytes.NewReader(b))
		if err != nil || configErr != nil || header != "data:image/"+format+";base64" || !domain.In([]string{"jpeg", "png", "webp"}, format) {
			return nil, domain.Invalid("images", "Choose valid PNG, JPEG or WebP images")
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 24000000 {
			return nil, domain.Invalid("images", "Use images up to 24 megapixels and 8192 pixels per side")
		}
		if _, _, err = image.Decode(bytes.NewReader(b)); err != nil {
			return nil, domain.Invalid("images", "Choose valid PNG, JPEG or WebP images")
		}
		out = append(out, db.ChatImage{Position: int16(n), Mime: mime, Data: b})
	}
	return out, nil
}

func (s *Service) ChatImage(ctx context.Context, a *Actor, id uuid.UUID, n int) (string, []byte, error) {
	if err := s.mayChat(a); err != nil {
		return "", nil, err
	}
	var mime string
	var b []byte
	err := s.pool.QueryRow(ctx, `select i.mime,i.data from chat_images i join chat_messages m on m.id=i.message_id join chat_threads t on m.thread_id=t.id where i.message_id=$1 and i.position=$2 and t.user_id=$3`, id, n, a.User.ID).Scan(&mime, &b)
	return mime, b, translate(err)
}
func (s *Service) chatAttachments(ctx context.Context, thread uuid.UUID, messages []ChatMessage) error {
	rows, err := many[struct {
		ID       uuid.UUID
		Position int16
	}](ctx, s.pool, `select m.id,i.position from chat_images i join chat_messages m on i.message_id=m.id where m.thread_id=$1 order by i.position`, thread)
	if err != nil {
		return err
	}
	index := make(map[uuid.UUID]*ChatMessage, len(messages))
	for i := range messages {
		index[messages[i].ID] = &messages[i]
	}
	for _, r := range rows {
		if m := index[r.ID]; m != nil {
			m.Images = append(m.Images, fmt.Sprintf("/codex/images/%s/%d", m.ID, r.Position))
		}
	}
	return nil
}
func (s *Service) chatInputs(ctx context.Context, id uuid.UUID) ([]string, error) {
	rows, err := many[db.ChatImage](ctx, s.pool, "select * from chat_images where message_id=$1 order by position", id)
	if err != nil {
		return nil, err
	}
	var images []string
	for _, r := range rows {
		images = append(images, "data:"+r.Mime+";base64,"+base64.StdEncoding.EncodeToString(r.Data))
	}
	return images, nil
}
