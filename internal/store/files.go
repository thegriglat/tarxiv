package store

import (
	"context"
	"fmt"

	"github.com/thegriglat/tarxiv/internal/model"
)

// GetFiles returns the cache state of a paper's files. Papers without a
// row get FileNone states and no error.
func (s *Store) GetFiles(ctx context.Context, paperID string) (model.Files, error) {
	f := model.Files{PaperID: paperID, PDFState: model.FileNone, TextState: model.FileNone}
	var pdfState, textState string
	var updated int64
	err := s.db.QueryRowContext(ctx, `
		SELECT pdf_path, pdf_state, pdf_error, text_path, text_state, text_error, updated_at
		FROM files WHERE paper_id = ?`, paperID).
		Scan(&f.PDFPath, &pdfState, &f.PDFError, &f.TextPath, &textState, &f.TextError, &updated)
	if isNoRows(err) {
		return f, nil
	}
	if err != nil {
		return f, fmt.Errorf("get files %s: %w", paperID, err)
	}
	f.PDFState, f.TextState, f.UpdatedAt = model.FileState(pdfState), model.FileState(textState), fromUnix(updated)
	return f, nil
}

// SetPDF records the PDF cache state of a paper.
func (s *Store) SetPDF(ctx context.Context, paperID string, state model.FileState, path, errMsg string) error {
	return s.setFile(ctx, "pdf", paperID, state, path, errMsg)
}

// SetText records the extracted-text cache state of a paper.
func (s *Store) SetText(ctx context.Context, paperID string, state model.FileState, path, errMsg string) error {
	return s.setFile(ctx, "text", paperID, state, path, errMsg)
}

// setFile upserts one half of a files row; kind is the trusted constant "pdf" or "text".
func (s *Store) setFile(ctx context.Context, kind, paperID string, state model.FileState, path, errMsg string) error {
	if !state.Valid() {
		return fmt.Errorf("set %s: invalid state %q", kind, state)
	}
	q := fmt.Sprintf(`
		INSERT INTO files (paper_id, %[1]s_path, %[1]s_state, %[1]s_error, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (paper_id) DO UPDATE SET %[1]s_path = excluded.%[1]s_path, %[1]s_state = excluded.%[1]s_state,
			%[1]s_error = excluded.%[1]s_error, updated_at = excluded.updated_at`, kind)
	if _, err := s.db.ExecContext(ctx, q, paperID, path, string(state), errMsg, unix(s.now())); err != nil {
		return fmt.Errorf("set %s %s: %w", kind, paperID, err)
	}
	return nil
}
