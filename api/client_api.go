package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/utils"
	"github.com/go-resty/resty/v2"
)

type AuthResponse struct {
	Ok       bool   `json:"Ok"`
	Msg      string `json:"Msg"`
	UserID   string `json:"UserId"`
	Username string `json:"Username"`
	Email    string `json:"Email"`
	Token    string `json:"Token"`
}

func (c *Client) Auth(email, password, host string) (*AuthResponse, error) {
	c.SetHost(host)

	resp, err := c.post("auth/login", map[string]string{
		"email": email,
		"pwd":   password,
	}, nil)
	if err != nil {
		return nil, err
	}

	var authResp AuthResponse
	if err := json.Unmarshal(resp.Body(), &authResp); err != nil {
		return nil, err
	}

	if authResp.Ok {
		c.SetToken(authResp.Token)
	}

	return &authResp, nil
}

func (c *Client) Logout() error {
	_, err := c.post("auth/logout", nil, nil)
	return err
}

type LastSyncStateResponse struct {
	Ok           bool   `json:"Ok"`
	LastSyncUsn  int64  `json:"LastSyncUsn"`
	LastSyncTime string `json:"LastSyncTime"`
	Msg          string `json:"Msg"`
}

func (s *LastSyncStateResponse) UnmarshalJSON(data []byte) error {
	var payload struct {
		Ok           bool            `json:"Ok"`
		LastSyncUsn  int64           `json:"LastSyncUsn"`
		LastSyncTime json.RawMessage `json:"LastSyncTime"`
		Msg          string          `json:"Msg"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return err
	}
	var syncTime string
	if len(payload.LastSyncTime) > 0 && string(payload.LastSyncTime) != "null" {
		if payload.LastSyncTime[0] == '"' {
			if err := json.Unmarshal(payload.LastSyncTime, &syncTime); err != nil {
				return err
			}
		} else {
			var number json.Number
			if err := json.Unmarshal(payload.LastSyncTime, &number); err != nil {
				return fmt.Errorf("invalid LastSyncTime: %w", err)
			}
			syncTime = number.String()
		}
	}
	s.Ok, s.LastSyncUsn, s.LastSyncTime, s.Msg = payload.Ok, payload.LastSyncUsn, syncTime, payload.Msg
	return nil
}

func (c *Client) GetLastSyncState() (*LastSyncStateResponse, error) {
	var resp *resty.Response
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		resp, err = c.get("user/getSyncState", nil)
		if c.Context().Err() != nil {
			break
		}
		if errors.Is(err, ErrNotLoggedIn) || err == nil && resp.StatusCode() < 500 {
			break
		}
		if attempt < 3 {
			c.waitRetry(time.Duration(attempt) * 500 * time.Millisecond)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("get sync state after 3 attempts: %w", err)
	}

	var state LastSyncStateResponse
	if err := json.Unmarshal(resp.Body(), &state); err != nil {
		return nil, err
	}
	if resp.IsError() || state.Msg != "" {
		return nil, fmt.Errorf("get sync state failed: %s", string(resp.Body()))
	}

	return &state, nil
}

func (c *Client) GetSyncNotebooks(afterUsn int64, maxEntry int) ([]*models.Notebook, error) {
	resp, err := c.get("notebook/getSyncNotebooks", map[string]string{
		"afterUsn": strconv.FormatInt(afterUsn, 10),
		"maxEntry": strconv.Itoa(maxEntry),
	})
	if err != nil {
		return nil, err
	}

	if err := checkSyncListResponse(resp.StatusCode(), resp.Body()); err != nil {
		return nil, err
	}
	var notebooks []*models.Notebook
	if err := json.Unmarshal(resp.Body(), &notebooks); err != nil {
		return nil, err
	}

	return notebooks, nil
}

func (c *Client) GetSyncNotes(afterUsn int64, maxEntry int) ([]*models.Note, error) {
	resp, err := c.get("note/getSyncNotes", map[string]string{
		"afterUsn": strconv.FormatInt(afterUsn, 10),
		"maxEntry": strconv.Itoa(maxEntry),
	})
	if err != nil {
		return nil, err
	}

	if err := checkSyncListResponse(resp.StatusCode(), resp.Body()); err != nil {
		return nil, err
	}
	var notes []*models.Note
	if err := json.Unmarshal(resp.Body(), &notes); err != nil {
		return nil, err
	}
	// This endpoint returns metadata only. The server's shared DTO includes
	// Content:"" as a placeholder; it is NOT a downloaded empty body.
	for _, note := range notes {
		if note != nil {
			note.Content = ""
			note.ContentPresent = false
		}
	}

	return notes, nil
}

func (c *Client) GetSyncNotesWithContent(afterUsn int64, maxEntry int) ([]*models.Note, error) {
	params := map[string]string{
		"afterUsn": strconv.FormatInt(afterUsn, 10),
		"maxEntry": strconv.Itoa(maxEntry),
	}
	var resp *resty.Response
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		resp, err = c.getWithClient(c.contentClient, "note/getSyncNotesWithContent", params)
		if c.Context().Err() != nil {
			break
		}
		if errors.Is(err, ErrNotLoggedIn) || err == nil && resp.StatusCode() < 500 {
			break
		}
		if attempt < 3 {
			c.waitRetry(time.Duration(attempt) * 500 * time.Millisecond)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("download note snapshot after 3 attempts: %w", err)
	}
	if err := checkSyncListResponse(resp.StatusCode(), resp.Body()); err != nil {
		return nil, err
	}
	var notes []*models.Note
	if err := json.Unmarshal(resp.Body(), &notes); err != nil {
		return nil, err
	}
	return notes, nil
}

func (c *Client) GetSyncTags(afterUsn int64, maxEntry int) ([]*models.Tag, error) {
	resp, err := c.get("tag/getSyncTags", map[string]string{
		"afterUsn": strconv.FormatInt(afterUsn, 10),
		"maxEntry": strconv.Itoa(maxEntry),
	})
	if err != nil {
		return nil, err
	}

	if err := checkSyncListResponse(resp.StatusCode(), resp.Body()); err != nil {
		return nil, err
	}
	var tags []*models.Tag
	if err := json.Unmarshal(resp.Body(), &tags); err != nil {
		return nil, err
	}

	return tags, nil
}

func checkSyncListResponse(status int, body []byte) error {
	if err := authenticationError(status, body); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(string(body))
	if status < 200 || status >= 300 || !strings.HasPrefix(trimmed, "[") {
		return fmt.Errorf("sync list request failed (HTTP %d): %s", status, trimmed)
	}
	return nil
}

func (c *Client) GetNoteContent(noteID string) (string, error) {
	var resp *resty.Response
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		resp, err = c.getWithClient(c.contentClient, "note/getNoteContent", map[string]string{"noteId": noteID})
		if c.Context().Err() != nil {
			break
		}
		if errors.Is(err, ErrNotLoggedIn) || err == nil && (resp.StatusCode() < 500 || attempt == 3) {
			break
		}
		if attempt < 3 {
			c.waitRetry(time.Duration(attempt) * 300 * time.Millisecond)
		}
	}
	if err != nil {
		return "", fmt.Errorf("download failed after 3 attempts: %w", err)
	}

	var fields map[string]json.RawMessage
	if resp.IsError() || json.Unmarshal(resp.Body(), &fields) != nil || fields["Content"] == nil {
		return "", fmt.Errorf("get note content %s failed: %s", noteID, string(resp.Body()))
	}
	var contentResp models.NoteContentAPI
	if err := json.Unmarshal(resp.Body(), &contentResp); err != nil {
		return "", err
	}

	return contentResp.Content, nil
}

func (c *Client) GetNote(noteID string) (*models.Note, error) {
	resp, err := c.get("note/getNote", map[string]string{
		"noteId": noteID,
	})
	if err != nil {
		return nil, err
	}

	var note models.Note
	if err := json.Unmarshal(resp.Body(), &note); err != nil {
		return nil, err
	}
	// Like GetSyncNotes, GetNote uses the metadata DTO, not a body snapshot.
	note.Content = ""
	note.ContentPresent = false

	return &note, nil
}

func (c *Client) GetImage(fileID, localPath string) (string, error) {
	return c.GetImageContext(c.Context(), fileID, localPath)
}

func (c *Client) GetImageContext(ctx context.Context, fileID, localPath string) (string, error) {
	resp, err := c.getWithClientContext(ctx, c.client, "file/getImage", map[string]string{
		"fileId": fileID,
	})
	if err != nil {
		return "", err
	}

	if resp.StatusCode() < 200 || resp.StatusCode() >= 300 {
		return "", fmt.Errorf("download image failed (HTTP %d)", resp.StatusCode())
	}
	contentType, _, _ := mime.ParseMediaType(resp.Header().Get("Content-Type"))
	if contentType != "" && !strings.HasPrefix(contentType, "image/") && contentType != "application/octet-stream" {
		return "", fmt.Errorf("download image returned %s instead of an image", contentType)
	}
	ext := "png"
	if strings.HasPrefix(contentType, "image/") {
		parts := strings.Split(contentType, "/")
		if len(parts) > 1 {
			ext = parts[1]
		}
	}

	filename := utils.UUID() + "." + ext
	fullPath := filepath.Join(localPath, filename)

	if err := os.WriteFile(fullPath, resp.Body(), 0644); err != nil {
		return "", err
	}

	return fullPath, nil
}

func (c *Client) GetAttach(fileID, localPath string) (string, string, error) {
	return c.GetAttachContext(c.Context(), fileID, localPath)
}

func (c *Client) GetAttachContext(ctx context.Context, fileID, localPath string) (string, string, error) {
	resp, err := c.getWithClientContext(ctx, c.client, "file/getAttach", map[string]string{
		"fileId": fileID,
	})
	if err != nil {
		return "", "", err
	}
	if resp.StatusCode() < 200 || resp.StatusCode() >= 300 {
		return "", "", &AttachmentDownloadError{FileID: fileID, Status: resp.StatusCode()}
	}

	contentDisposition := resp.Header().Get("Content-Disposition")
	disposition, _, dispositionErr := mime.ParseMediaType(contentDisposition)
	if dispositionErr != nil || disposition != "attachment" {
		return "", "", fmt.Errorf("attachment %s response is not a download", fileID)
	}

	var ext, filename string
	if contentDisposition != "" {
		re := regexp.MustCompile(`filename="(.+?)"`)
		matches := re.FindStringSubmatch(contentDisposition)
		if len(matches) > 1 {
			filename = matches[1]
			parts := strings.Split(filename, ".")
			if len(parts) > 1 {
				ext = parts[len(parts)-1]
			}
		}
	}

	if filename == "" {
		filename = utils.UUID()
		if ext != "" {
			filename += "." + ext
		}
	}

	// Concurrent attachments may share a display filename. Never overwrite
	// another download (or trust a server-supplied filename as a local path).
	fullPath := filepath.Join(localPath, utils.UUID()+filepath.Ext(filepath.Base(filename)))

	if err := os.WriteFile(fullPath, resp.Body(), 0644); err != nil {
		return "", "", err
	}

	return fullPath, filename, nil
}

type APIResponse struct {
	Ok       bool             `json:"Ok"`
	Msg      string           `json:"Msg"`
	Notebook *models.Notebook `json:",omitempty"`
	Note     *models.Note     `json:",omitempty"`
	Usn      int64            `json:"Usn"`
}

// checkAPIResponse turns the server's {Ok:false, Msg:...} response into an
// error.  The old client callers all treat a nil model as success, which can
// leave a local note dirty while the UI reports that sync completed.
func checkAPIResponse(resp *APIResponse, operation string) error {
	if resp == nil {
		return fmt.Errorf("%s failed: empty response", operation)
	}
	if !resp.Ok {
		if resp.Msg == "" {
			return fmt.Errorf("%s failed", operation)
		}
		return fmt.Errorf("%s failed: %s", operation, resp.Msg)
	}
	return nil
}

func decodeNoteResponse(body []byte, operation string) (*models.Note, error) {
	var envelope struct {
		Ok   *bool        `json:"Ok"`
		Msg  string       `json:"Msg"`
		Note *models.Note `json:"Note"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	if envelope.Ok != nil {
		if !*envelope.Ok {
			if envelope.Msg == "" {
				return nil, fmt.Errorf("%s failed", operation)
			}
			return nil, fmt.Errorf("%s failed: %s", operation, envelope.Msg)
		}
		if envelope.Note == nil {
			return nil, fmt.Errorf("%s failed: missing note", operation)
		}
		return envelope.Note, nil
	}
	var note models.Note
	if err := json.Unmarshal(body, &note); err != nil {
		return nil, err
	}
	if note.NoteID == "" {
		return nil, fmt.Errorf("%s failed: missing note", operation)
	}
	return &note, nil
}

func decodeNotebookResponse(body []byte, operation string) (*models.Notebook, error) {
	var envelope struct {
		Ok       *bool            `json:"Ok"`
		Msg      string           `json:"Msg"`
		Notebook *models.Notebook `json:"Notebook"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	if envelope.Ok != nil {
		if !*envelope.Ok {
			if envelope.Msg == "" {
				return nil, fmt.Errorf("%s failed", operation)
			}
			return nil, fmt.Errorf("%s failed: %s", operation, envelope.Msg)
		}
		if envelope.Notebook == nil {
			return nil, fmt.Errorf("%s failed: missing notebook", operation)
		}
		return envelope.Notebook, nil
	}
	var notebook models.Notebook
	if err := json.Unmarshal(body, &notebook); err != nil {
		return nil, err
	}
	if notebook.NotebookID == "" {
		return nil, fmt.Errorf("%s failed: missing notebook", operation)
	}
	return &notebook, nil
}

type HistoryListResponse struct {
	Ok   bool                 `json:"Ok"`
	Msg  string               `json:"Msg"`
	Item []models.HistoryMeta `json:"Item"`
}

type HistoryContentResponse struct {
	Ok   bool                 `json:"Ok"`
	Msg  string               `json:"Msg"`
	Item *models.HistoryEntry `json:"Item"`
}

// GetHistories returns history metadata. The server intentionally does not
// include the (potentially large) content in this response.
func (c *Client) GetHistories(noteID string) ([]models.HistoryMeta, error) {
	resp, err := c.get("note/getHistories", map[string]string{"noteId": noteID})
	if err != nil {
		return nil, err
	}
	var result HistoryListResponse
	if err := json.Unmarshal(resp.Body(), &result); err != nil {
		return nil, err
	}
	if !result.Ok {
		return nil, fmt.Errorf("get histories failed: %s", result.Msg)
	}
	return result.Item, nil
}

// GetHistoryContent fetches one history entry. New servers identify versions
// by the stable historyId; index is retained for old Leanote compatibility.
func (c *Client) GetHistoryContent(noteID string, index int) (*models.HistoryEntry, error) {
	return c.GetHistoryContentByID(noteID, "", index)
}

// GetHistoryContentByID fetches a history entry by stable ID when available.
// The index fallback is needed for old servers and old local history records.
func (c *Client) GetHistoryContentByID(noteID, historyID string, index int) (*models.HistoryEntry, error) {
	params := map[string]string{"noteId": noteID}
	if historyID != "" {
		params["historyId"] = historyID
	} else {
		params["index"] = strconv.Itoa(index)
	}
	resp, err := c.get("note/getHistoryContent", params)
	if err != nil {
		return nil, err
	}
	var result HistoryContentResponse
	if err := json.Unmarshal(resp.Body(), &result); err != nil {
		return nil, err
	}
	if !result.Ok {
		return nil, fmt.Errorf("get history content failed: %s", result.Msg)
	}
	return result.Item, nil
}

func (c *Client) AddNotebook(nb *models.Notebook) (*models.Notebook, error) {
	resp, err := c.post("client/notebook/add", map[string]string{
		"title":            nb.Title,
		"seq":              strconv.Itoa(int(nb.Seq)),
		"parentNotebookId": nb.ParentNotebookID,
	}, nil)
	if err != nil {
		return nil, err
	}

	return decodeNotebookResponse(resp.Body(), "add notebook")
}

func (c *Client) UpdateNotebook(nb *models.Notebook) (*models.Notebook, error) {
	resp, err := c.post("client/notebook/update", map[string]string{
		"notebookId":       nb.ServerNotebookID,
		"title":            nb.Title,
		"usn":              strconv.FormatInt(nb.Usn, 10),
		"seq":              strconv.Itoa(int(nb.Seq)),
		"parentNotebookId": nb.ParentNotebookID,
	}, nil)
	if err != nil {
		return nil, err
	}

	return decodeNotebookResponse(resp.Body(), "update notebook")
}

func (c *Client) DeleteNotebook(nb *models.Notebook) (*APIResponse, error) {
	resp, err := c.post("client/notebook/delete", map[string]string{
		"notebookId":  nb.ServerNotebookID,
		"usn":         strconv.FormatInt(nb.Usn, 10),
		"deleteNotes": strconv.FormatBool(nb.DeleteNotes),
	}, nil)
	if err != nil {
		return nil, err
	}

	var apiResp APIResponse
	if err := json.Unmarshal(resp.Body(), &apiResp); err != nil {
		return nil, err
	}
	if err := checkAPIResponse(&apiResp, "delete notebook"); err != nil {
		return &apiResp, err
	}

	return &apiResp, nil
}

func (c *Client) AddNote(note *models.Note) (*models.Note, error) {
	data := map[string]interface{}{
		"ClientNoteId":       note.NoteID,
		"BlockExternalMedia": note.BlockExternalMedia,
		"Title":              note.Title,
		"NotebookId":         note.NotebookID,
		"Content":            note.Content,
		"IsMarkdown":         note.IsMarkdown,
		"Tags":               note.Tags,
		"IsBlog":             note.IsBlog,
		"IsStar":             note.IsStar,
		"Files":              note.Files,
		"FileDatas":          note.FileDatas,
	}
	if note.CreatedTime != nil {
		data["CreatedTime"] = note.CreatedTime.Format(time.RFC3339Nano)
	}
	if note.ImportedUpdatedTime != nil {
		data["UpdatedTime"] = note.ImportedUpdatedTime.Format(time.RFC3339Nano)
	}
	// Ordinary edits continue to use server-assigned modification times.

	resp, err := c.postNoteUpload("note/addNote", data, nil)
	if err != nil {
		return nil, err
	}

	return decodeNoteResponse(resp.Body(), "add note")
}

func (c *Client) UpdateNote(note *models.Note) (*models.Note, error) {
	data := map[string]interface{}{
		"NoteId":             note.ServerNoteID,
		"BlockExternalMedia": note.BlockExternalMedia,
		"NotebookId":         note.NotebookID,
		"Title":              note.Title,
		"Usn":                note.Usn,
		"IsTrash":            note.IsTrash,
		"IsBlog":             note.IsBlog,
		"IsStar":             note.IsStar,
		"IsMarkdown":         note.IsMarkdown,
		"Tags":               note.Tags,
		"ClearTags":          len(note.Tags) == 0,
		"Files":              note.Files,
		"FileDatas":          note.FileDatas,
	}
	if note.CreatedTime != nil {
		data["CreatedTime"] = note.CreatedTime.Format(time.RFC3339Nano)
	}
	// UpdatedTime is assigned by the server; local edit time stays in SQLite.

	if note.ContentIsDirty {
		data["Content"] = note.Content
		if note.IsMarkdown {
			data["Abstract"] = note.Abstract
		}
	}

	resp, err := c.postNoteUpload("note/updateNote", data, nil)
	if err != nil {
		return nil, err
	}

	return decodeNoteResponse(resp.Body(), "update note")
}

func (c *Client) DeleteTrash(note *models.Note) (*APIResponse, error) {
	resp, err := c.post("client/note/deleteTrash", map[string]string{
		"noteId": note.ServerNoteID,
		"usn":    strconv.FormatInt(note.Usn, 10),
	}, nil)
	if err != nil {
		return nil, err
	}

	var apiResp APIResponse
	if err := json.Unmarshal(resp.Body(), &apiResp); err != nil {
		return nil, err
	}
	if err := checkAPIResponse(&apiResp, "delete note"); err != nil {
		return &apiResp, err
	}

	return &apiResp, nil
}

func (c *Client) AddTag(title string) (*models.Tag, error) {
	resp, err := c.post("tag/addTag", map[string]string{
		"tag": title,
	}, nil)
	if err != nil {
		return nil, err
	}

	var tag models.Tag
	if err := json.Unmarshal(resp.Body(), &tag); err != nil {
		return nil, err
	}

	return &tag, nil
}

func (c *Client) DeleteTag(tag *models.Tag) (*APIResponse, error) {
	resp, err := c.post("tag/deleteTag", map[string]string{
		"tag": tag.Tag,
		"usn": strconv.FormatInt(tag.Usn, 10),
	}, nil)
	if err != nil {
		return nil, err
	}

	var apiResp APIResponse
	if err := json.Unmarshal(resp.Body(), &apiResp); err != nil {
		return nil, err
	}
	if err := checkAPIResponse(&apiResp, "delete tag"); err != nil {
		return &apiResp, err
	}

	return &apiResp, nil
}
