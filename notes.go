package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxUploadSize = 8 << 20 // 8 MB
	dateLayout    = "2006-01-02"
)

var allowedInterestTypes = map[string]bool{
	"monthly_per_hundred": true,
	"yearly_per_hundred":  true,
	"percentage":          true,
}

// allowedMembers lists the people a note can belong to, in canonical order.
var allowedMembers = []string{"Kiran", "Vinay", "Dad"}

// parseMembers validates submitted member names, drops duplicates and returns
// them in canonical order. The result is never nil. A non-empty message means
// a value was not one of allowedMembers.
func parseMembers(values []string) ([]string, string) {
	selected := map[string]bool{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		known := false
		for _, m := range allowedMembers {
			if m == v {
				known = true
				break
			}
		}
		if !known {
			return nil, "members must be any of Kiran, Vinay, Dad"
		}
		selected[v] = true
	}
	members := []string{}
	for _, m := range allowedMembers {
		if selected[m] {
			members = append(members, m)
		}
	}
	return members, ""
}

// scanMembers decodes the JSON produced by to_json(members) into a non-nil slice.
func scanMembers(raw []byte) []string {
	members := []string{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &members); err != nil || members == nil {
			return []string{}
		}
	}
	return members
}

var allowedImageTypes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/webp": true,
}

var allowedPaymentTypes = map[string]bool{
	"interest":  true,
	"principal": true,
}

type Note struct {
	ID              int64    `json:"id"`
	BorrowerName    string   `json:"borrower_name"`
	BorrowerPhone   string   `json:"borrower_phone"`
	WitnessName     string   `json:"witness_name"`
	WitnessPhone    string   `json:"witness_phone"`
	PrincipalAmount float64  `json:"principal_amount"`
	InterestRate    float64  `json:"interest_rate"`
	InterestType    string   `json:"interest_type"`
	NoteDate        string   `json:"note_date"`
	Description     string   `json:"description"`
	Members         []string `json:"members"`
	HasImage        bool     `json:"has_image"`
	IsCompleted     bool     `json:"is_completed"`
	CompletedAt     *string  `json:"completed_at"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at"`
}

// NoteLog is a single row in the unified activity feed for a note: either a
// payment (amount/payment_type/paid_on set) or a plain event — created,
// updated, completed, reactivated (those three fields left nil).
type NoteLog struct {
	ID          int64    `json:"id"`
	LogType     string   `json:"log_type"`
	Detail      string   `json:"detail"`
	Amount      *float64 `json:"amount,omitempty"`
	PaymentType *string  `json:"payment_type,omitempty"`
	PaidOn      *string  `json:"paid_on,omitempty"`
	CreatedAt   string   `json:"created_at"`
}

// NoteDetail embeds Note so encoding/json flattens Note's fields into the
// same JSON object as Logs/totals — the client sees one flat object.
type NoteDetail struct {
	Note
	Logs                []NoteLog `json:"logs"`
	TotalInterestPaid   float64   `json:"total_interest_paid"`
	TotalPrincipalPaid  float64   `json:"total_principal_paid"`
	PrincipalRemaining  float64   `json:"principal_remaining"`
	InterestEarnedSoFar float64   `json:"interest_earned_so_far"`
}

type noteFields struct {
	BorrowerName    string
	BorrowerPhone   string
	WitnessName     string
	WitnessPhone    string
	PrincipalAmount float64
	InterestRate    float64
	InterestType    string
	NoteDate        time.Time
	Description     string
	Members         []string
}

// parseNoteFields reads and validates the shared create/update form fields.
// Returns a non-empty message when validation fails.
func parseNoteFields(r *http.Request) (noteFields, string) {
	var f noteFields
	f.BorrowerName = strings.TrimSpace(r.FormValue("borrower_name"))
	f.BorrowerPhone = strings.TrimSpace(r.FormValue("borrower_phone"))
	f.WitnessName = strings.TrimSpace(r.FormValue("witness_name"))
	f.WitnessPhone = strings.TrimSpace(r.FormValue("witness_phone"))
	f.InterestType = strings.TrimSpace(r.FormValue("interest_type"))
	f.Description = strings.TrimSpace(r.FormValue("description"))

	if f.BorrowerName == "" || f.BorrowerPhone == "" || f.WitnessName == "" || f.WitnessPhone == "" {
		return f, "borrower name/phone and witness name/phone are required"
	}

	principalAmount, err := strconv.ParseFloat(r.FormValue("principal_amount"), 64)
	if err != nil || principalAmount <= 0 {
		return f, "principal_amount must be a positive number"
	}
	f.PrincipalAmount = principalAmount

	interestRate, err := strconv.ParseFloat(r.FormValue("interest_rate"), 64)
	if err != nil || interestRate < 0 {
		return f, "interest_rate must be a non-negative number"
	}
	f.InterestRate = interestRate

	if !allowedInterestTypes[f.InterestType] {
		return f, "interest_type must be one of monthly_per_hundred, yearly_per_hundred, percentage"
	}

	noteDate, err := time.Parse(dateLayout, strings.TrimSpace(r.FormValue("note_date")))
	if err != nil {
		return f, "note_date must be in YYYY-MM-DD format"
	}
	f.NoteDate = noteDate

	members, errMsg := parseMembers(r.Form["members"])
	if errMsg != "" {
		return f, errMsg
	}
	f.Members = members

	return f, ""
}

// logNoteEvent records a plain (non-payment) activity-log entry. A failure
// here is logged but never fails the caller's request — the primary
// operation already succeeded.
func (a *app) logNoteEvent(noteID int64, logType, detail string) {
	if _, err := a.db.Exec(
		`INSERT INTO note_logs (note_id, log_type, detail) VALUES ($1, $2, $3)`,
		noteID, logType, detail,
	); err != nil {
		log.Printf("log note event (note %d, %s): %v", noteID, logType, err)
	}
}

func joinMembers(m []string) string {
	if len(m) == 0 {
		return "none"
	}
	return strings.Join(m, ", ")
}

// diffNoteFields builds a human-readable summary of what changed between two
// versions of a note's editable fields, for the "updated" activity log entry.
func diffNoteFields(old, new noteFields, imageReplaced bool) string {
	var parts []string

	if old.BorrowerName != new.BorrowerName {
		parts = append(parts, fmt.Sprintf("borrower name: %q → %q", old.BorrowerName, new.BorrowerName))
	}
	if old.BorrowerPhone != new.BorrowerPhone {
		parts = append(parts, fmt.Sprintf("borrower phone: %q → %q", old.BorrowerPhone, new.BorrowerPhone))
	}
	if old.WitnessName != new.WitnessName {
		parts = append(parts, fmt.Sprintf("witness name: %q → %q", old.WitnessName, new.WitnessName))
	}
	if old.WitnessPhone != new.WitnessPhone {
		parts = append(parts, fmt.Sprintf("witness phone: %q → %q", old.WitnessPhone, new.WitnessPhone))
	}
	if old.PrincipalAmount != new.PrincipalAmount {
		parts = append(parts, fmt.Sprintf("principal: %.2f → %.2f", old.PrincipalAmount, new.PrincipalAmount))
	}
	if old.InterestRate != new.InterestRate {
		parts = append(parts, fmt.Sprintf("interest rate: %.2f → %.2f", old.InterestRate, new.InterestRate))
	}
	if old.InterestType != new.InterestType {
		parts = append(parts, fmt.Sprintf("interest type: %s → %s", old.InterestType, new.InterestType))
	}
	if !old.NoteDate.Equal(new.NoteDate) {
		parts = append(parts, fmt.Sprintf("note date: %s → %s", old.NoteDate.Format(dateLayout), new.NoteDate.Format(dateLayout)))
	}
	if old.Description != new.Description {
		parts = append(parts, "description updated")
	}
	if !slices.Equal(old.Members, new.Members) {
		parts = append(parts, fmt.Sprintf("members: %s → %s", joinMembers(old.Members), joinMembers(new.Members)))
	}
	if imageReplaced {
		parts = append(parts, "bond image updated")
	}

	return strings.Join(parts, "; ")
}

// parseOptionalImage reads an optional bond_image file part, sniffing its
// real content type rather than trusting the client-declared one. Returns
// (nil, "", "") when no image was attached.
func parseOptionalImage(r *http.Request) ([]byte, string, string) {
	file, header, err := r.FormFile("bond_image")
	if err == nil && header.Size == 0 {
		file.Close()
		err = http.ErrMissingFile
	}
	if err != nil {
		if errors.Is(err, http.ErrMissingFile) {
			return nil, "", ""
		}
		return nil, "", "failed to read uploaded image"
	}
	defer file.Close()

	buf := make([]byte, 512)
	n, readErr := file.Read(buf)
	if readErr != nil && readErr != io.EOF {
		return nil, "", "failed to read uploaded image"
	}
	detectedType := http.DetectContentType(buf[:n])
	if !allowedImageTypes[detectedType] {
		return nil, "", "bond_image must be a JPEG, PNG, or WEBP image"
	}

	rest, readErr := io.ReadAll(file)
	if readErr != nil {
		return nil, "", "failed to read uploaded image"
	}

	return append(buf[:n], rest...), detectedType, ""
}

// create note api
func (a *app) notesCreateHandler(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r)
	if !ok {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	if err := r.ParseMultipartForm(maxUploadSize); err != nil {
		http.Error(w, "request too large or malformed", http.StatusBadRequest)
		return
	}

	fields, errMsg := parseNoteFields(r)
	if errMsg != "" {
		http.Error(w, errMsg, http.StatusBadRequest)
		return
	}

	imageBytes, imageType, errMsg := parseOptionalImage(r)
	if errMsg != "" {
		http.Error(w, errMsg, http.StatusBadRequest)
		return
	}

	var (
		id        int64
		createdAt time.Time
	)
	err := a.db.QueryRowContext(r.Context(),
		`INSERT INTO notes (
			user_id, borrower_name, borrower_phone, witness_name, witness_phone,
			principal_amount, interest_rate, interest_type, note_date, description,
			bond_image, bond_image_type, members
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING id, created_at`,
		userID, fields.BorrowerName, fields.BorrowerPhone, fields.WitnessName, fields.WitnessPhone,
		fields.PrincipalAmount, fields.InterestRate, fields.InterestType, fields.NoteDate, fields.Description,
		nullableBytes(imageBytes), nullableString(imageType), fields.Members,
	).Scan(&id, &createdAt)
	if err != nil {
		log.Printf("create note: %v", err)
		http.Error(w, "failed to create note", http.StatusInternalServerError)
		return
	}
	a.logNoteEvent(id, "created", "Note created")

	note := Note{
		ID:              id,
		BorrowerName:    fields.BorrowerName,
		BorrowerPhone:   fields.BorrowerPhone,
		WitnessName:     fields.WitnessName,
		WitnessPhone:    fields.WitnessPhone,
		PrincipalAmount: fields.PrincipalAmount,
		InterestRate:    fields.InterestRate,
		InterestType:    fields.InterestType,
		NoteDate:        fields.NoteDate.Format(dateLayout),
		Description:     fields.Description,
		Members:         fields.Members,
		HasImage:        len(imageBytes) > 0,
		CreatedAt:       createdAt.Format(time.RFC3339),
		UpdatedAt:       createdAt.Format(time.RFC3339),
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(note)
}

// list notes api
func (a *app) notesListHandler(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r)
	if !ok {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")

	rows, err := a.db.QueryContext(r.Context(),
		`SELECT id, borrower_name, borrower_phone, witness_name, witness_phone,
			principal_amount, interest_rate, interest_type, note_date, description,
			(bond_image IS NOT NULL) AS has_image, is_completed, completed_at, created_at, updated_at,
			to_json(members)
		 FROM notes
		 WHERE user_id = $1
		 ORDER BY is_completed ASC, id DESC`,
		userID,
	)
	if err != nil {
		log.Printf("list notes: %v", err)
		http.Error(w, "failed to fetch notes", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	notes := []Note{}
	for rows.Next() {
		var (
			n           Note
			noteDate    time.Time
			completedAt sql.NullTime
			createdAt   time.Time
			updatedAt   time.Time
			membersJSON []byte
		)
		if err := rows.Scan(
			&n.ID, &n.BorrowerName, &n.BorrowerPhone, &n.WitnessName, &n.WitnessPhone,
			&n.PrincipalAmount, &n.InterestRate, &n.InterestType, &noteDate, &n.Description,
			&n.HasImage, &n.IsCompleted, &completedAt, &createdAt, &updatedAt, &membersJSON,
		); err != nil {
			log.Printf("scan note: %v", err)
			http.Error(w, "failed to fetch notes", http.StatusInternalServerError)
			return
		}
		n.NoteDate = noteDate.Format(dateLayout)
		n.CreatedAt = createdAt.Format(time.RFC3339)
		n.UpdatedAt = updatedAt.Format(time.RFC3339)
		n.Members = scanMembers(membersJSON)
		if completedAt.Valid {
			s := completedAt.Time.Format(time.RFC3339)
			n.CompletedAt = &s
		}
		notes = append(notes, n)
	}
	if err := rows.Err(); err != nil {
		log.Printf("list notes rows: %v", err)
		http.Error(w, "failed to fetch notes", http.StatusInternalServerError)
		return
	}

	json.NewEncoder(w).Encode(notes)
}

// note detail api — full note + payment history + running totals
func (a *app) noteDetailHandler(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r)
	if !ok {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	noteID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid note id", http.StatusBadRequest)
		return
	}

	var (
		n           Note
		noteDate    time.Time
		completedAt sql.NullTime
		createdAt   time.Time
		updatedAt   time.Time
		membersJSON []byte
	)
	err = a.db.QueryRowContext(r.Context(),
		`SELECT id, borrower_name, borrower_phone, witness_name, witness_phone,
			principal_amount, interest_rate, interest_type, note_date, description,
			(bond_image IS NOT NULL) AS has_image, is_completed, completed_at, created_at, updated_at,
			to_json(members)
		 FROM notes WHERE id = $1 AND user_id = $2`,
		noteID, userID,
	).Scan(
		&n.ID, &n.BorrowerName, &n.BorrowerPhone, &n.WitnessName, &n.WitnessPhone,
		&n.PrincipalAmount, &n.InterestRate, &n.InterestType, &noteDate, &n.Description,
		&n.HasImage, &n.IsCompleted, &completedAt, &createdAt, &updatedAt, &membersJSON,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "note not found", http.StatusNotFound)
			return
		}
		log.Printf("get note: %v", err)
		http.Error(w, "failed to fetch note", http.StatusInternalServerError)
		return
	}
	n.Members = scanMembers(membersJSON)
	n.NoteDate = noteDate.Format(dateLayout)
	n.CreatedAt = createdAt.Format(time.RFC3339)
	n.UpdatedAt = updatedAt.Format(time.RFC3339)
	if completedAt.Valid {
		s := completedAt.Time.Format(time.RFC3339)
		n.CompletedAt = &s
	}

	rows, err := a.db.QueryContext(r.Context(),
		`SELECT id, log_type, detail, amount, payment_type, paid_on, created_at
		 FROM note_logs WHERE note_id = $1 ORDER BY created_at DESC, id DESC`,
		noteID,
	)
	if err != nil {
		log.Printf("list note logs: %v", err)
		http.Error(w, "failed to fetch note", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	logs := []NoteLog{}
	var totalInterest, totalPrincipal float64
	for rows.Next() {
		var (
			entry       NoteLog
			amount      sql.NullFloat64
			paymentType sql.NullString
			paidOn      sql.NullTime
			createdAt   time.Time
		)
		if err := rows.Scan(
			&entry.ID, &entry.LogType, &entry.Detail, &amount, &paymentType, &paidOn, &createdAt,
		); err != nil {
			log.Printf("scan note log: %v", err)
			http.Error(w, "failed to fetch note", http.StatusInternalServerError)
			return
		}
		entry.CreatedAt = createdAt.Format(time.RFC3339)

		if entry.LogType == "payment" {
			entry.Amount = &amount.Float64
			entry.PaymentType = &paymentType.String
			paidOnStr := paidOn.Time.Format(dateLayout)
			entry.PaidOn = &paidOnStr

			if paymentType.String == "interest" {
				totalInterest += amount.Float64
			} else {
				totalPrincipal += amount.Float64
			}
		}

		logs = append(logs, entry)
	}
	if err := rows.Err(); err != nil {
		log.Printf("list note logs rows: %v", err)
		http.Error(w, "failed to fetch note", http.StatusInternalServerError)
		return
	}

	outstanding := n.PrincipalAmount - totalPrincipal
	if outstanding < 0 {
		outstanding = 0
	}

	// Interest accrues from note_date up to today — or, once the note is
	// marked completed, it freezes as of that completion date instead of
	// continuing to grow on a settled loan.
	accrualEnd := time.Now().UTC().Truncate(24 * time.Hour)
	if completedAt.Valid {
		accrualEnd = completedAt.Time.UTC().Truncate(24 * time.Hour)
	}
	daysElapsed := accrualEnd.Sub(noteDate).Hours() / 24
	if daysElapsed < 0 {
		daysElapsed = 0
	}

	// interest_earned_so_far is what's accrued minus what's already been
	// paid against it — not a raw cumulative total.
	interestEarned := outstanding*dailyInterestRate(n.InterestType, n.InterestRate)*daysElapsed - totalInterest
	if interestEarned < 0 {
		interestEarned = 0
	}

	detail := NoteDetail{
		Note:                n,
		Logs:                logs,
		TotalInterestPaid:   totalInterest,
		TotalPrincipalPaid:  totalPrincipal,
		PrincipalRemaining:  outstanding,
		InterestEarnedSoFar: interestEarned,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(detail)
}

// edit note api — full replace of the editable fields; bond_image is only
// replaced when a new file is attached, otherwise the existing one is kept.
func (a *app) noteUpdateHandler(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r)
	if !ok {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	noteID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid note id", http.StatusBadRequest)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	if err := r.ParseMultipartForm(maxUploadSize); err != nil {
		http.Error(w, "request too large or malformed", http.StatusBadRequest)
		return
	}

	fields, errMsg := parseNoteFields(r)
	if errMsg != "" {
		http.Error(w, errMsg, http.StatusBadRequest)
		return
	}

	imageBytes, imageType, errMsg := parseOptionalImage(r)
	if errMsg != "" {
		http.Error(w, errMsg, http.StatusBadRequest)
		return
	}

	var (
		old            noteFields
		oldNoteDate    time.Time
		oldMembersJSON []byte
	)
	err = a.db.QueryRowContext(r.Context(),
		`SELECT borrower_name, borrower_phone, witness_name, witness_phone,
			principal_amount, interest_rate, interest_type, note_date, description,
			to_json(members)
		 FROM notes WHERE id = $1 AND user_id = $2`,
		noteID, userID,
	).Scan(
		&old.BorrowerName, &old.BorrowerPhone, &old.WitnessName, &old.WitnessPhone,
		&old.PrincipalAmount, &old.InterestRate, &old.InterestType, &oldNoteDate, &old.Description,
		&oldMembersJSON,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "note not found", http.StatusNotFound)
			return
		}
		log.Printf("get note for update: %v", err)
		http.Error(w, "failed to update note", http.StatusInternalServerError)
		return
	}
	old.NoteDate = oldNoteDate
	old.Members = scanMembers(oldMembersJSON)

	var res sql.Result
	if len(imageBytes) > 0 {
		res, err = a.db.ExecContext(r.Context(),
			`UPDATE notes SET
				borrower_name = $1, borrower_phone = $2, witness_name = $3, witness_phone = $4,
				principal_amount = $5, interest_rate = $6, interest_type = $7, note_date = $8,
				description = $9, bond_image = $10, bond_image_type = $11, members = $12, updated_at = now()
			 WHERE id = $13 AND user_id = $14`,
			fields.BorrowerName, fields.BorrowerPhone, fields.WitnessName, fields.WitnessPhone,
			fields.PrincipalAmount, fields.InterestRate, fields.InterestType, fields.NoteDate,
			fields.Description, imageBytes, imageType, fields.Members, noteID, userID,
		)
	} else {
		res, err = a.db.ExecContext(r.Context(),
			`UPDATE notes SET
				borrower_name = $1, borrower_phone = $2, witness_name = $3, witness_phone = $4,
				principal_amount = $5, interest_rate = $6, interest_type = $7, note_date = $8,
				description = $9, members = $10, updated_at = now()
			 WHERE id = $11 AND user_id = $12`,
			fields.BorrowerName, fields.BorrowerPhone, fields.WitnessName, fields.WitnessPhone,
			fields.PrincipalAmount, fields.InterestRate, fields.InterestType, fields.NoteDate,
			fields.Description, fields.Members, noteID, userID,
		)
	}
	if err != nil {
		log.Printf("update note: %v", err)
		http.Error(w, "failed to update note", http.StatusInternalServerError)
		return
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		http.Error(w, "note not found", http.StatusNotFound)
		return
	}

	if diff := diffNoteFields(old, fields, len(imageBytes) > 0); diff != "" {
		a.logNoteEvent(noteID, "updated", diff)
	}

	w.WriteHeader(http.StatusNoContent)
}

// delete note api
func (a *app) noteDeleteHandler(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r)
	if !ok {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	noteID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid note id", http.StatusBadRequest)
		return
	}

	res, err := a.db.ExecContext(r.Context(), `DELETE FROM notes WHERE id = $1 AND user_id = $2`, noteID, userID)
	if err != nil {
		log.Printf("delete note: %v", err)
		http.Error(w, "failed to delete note", http.StatusInternalServerError)
		return
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		http.Error(w, "note not found", http.StatusNotFound)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

type completeRequest struct {
	Completed bool `json:"completed"`
}

// mark note completed/active api
func (a *app) noteCompleteHandler(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r)
	if !ok {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	noteID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid note id", http.StatusBadRequest)
		return
	}

	var body completeRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	var res sql.Result
	if body.Completed {
		res, err = a.db.ExecContext(r.Context(),
			`UPDATE notes SET is_completed = true, completed_at = now(), updated_at = now()
			 WHERE id = $1 AND user_id = $2`, noteID, userID)
	} else {
		res, err = a.db.ExecContext(r.Context(),
			`UPDATE notes SET is_completed = false, completed_at = NULL, updated_at = now()
			 WHERE id = $1 AND user_id = $2`, noteID, userID)
	}
	if err != nil {
		log.Printf("set note completion: %v", err)
		http.Error(w, "failed to update note", http.StatusInternalServerError)
		return
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		http.Error(w, "note not found", http.StatusNotFound)
		return
	}

	if body.Completed {
		a.logNoteEvent(noteID, "completed", "Marked as completed")
	} else {
		a.logNoteEvent(noteID, "reactivated", "Marked as active")
	}

	w.WriteHeader(http.StatusNoContent)
}

type createPaymentRequest struct {
	Amount      float64 `json:"amount"`
	PaymentType string  `json:"payment_type"`
	PaidOn      string  `json:"paid_on"`
	Note        string  `json:"note"`
}

// add payment api — records a payment against a note's history
func (a *app) notePaymentCreateHandler(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r)
	if !ok {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	noteID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid note id", http.StatusBadRequest)
		return
	}

	var body createPaymentRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if body.Amount <= 0 {
		http.Error(w, "amount must be a positive number", http.StatusBadRequest)
		return
	}
	if !allowedPaymentTypes[body.PaymentType] {
		http.Error(w, "payment_type must be interest or principal", http.StatusBadRequest)
		return
	}
	paidOn, err := time.Parse(dateLayout, strings.TrimSpace(body.PaidOn))
	if err != nil {
		http.Error(w, "paid_on must be in YYYY-MM-DD format", http.StatusBadRequest)
		return
	}
	note := strings.TrimSpace(body.Note)

	var exists bool
	err = a.db.QueryRowContext(r.Context(),
		`SELECT EXISTS (SELECT 1 FROM notes WHERE id = $1 AND user_id = $2)`, noteID, userID,
	).Scan(&exists)
	if err != nil {
		log.Printf("check note ownership: %v", err)
		http.Error(w, "failed to add payment", http.StatusInternalServerError)
		return
	}
	if !exists {
		http.Error(w, "note not found", http.StatusNotFound)
		return
	}

	var (
		id        int64
		createdAt time.Time
	)
	err = a.db.QueryRowContext(r.Context(),
		`INSERT INTO note_logs (note_id, log_type, detail, amount, payment_type, paid_on)
		 VALUES ($1, 'payment', $2, $3, $4, $5)
		 RETURNING id, created_at`,
		noteID, note, body.Amount, body.PaymentType, paidOn,
	).Scan(&id, &createdAt)
	if err != nil {
		log.Printf("create payment: %v", err)
		http.Error(w, "failed to add payment", http.StatusInternalServerError)
		return
	}

	amount := body.Amount
	paymentType := body.PaymentType
	paidOnStr := paidOn.Format(dateLayout)
	entry := NoteLog{
		ID:          id,
		LogType:     "payment",
		Detail:      note,
		Amount:      &amount,
		PaymentType: &paymentType,
		PaidOn:      &paidOnStr,
		CreatedAt:   createdAt.Format(time.RFC3339),
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(entry)
}

// note bond image api
func (a *app) noteImageHandler(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r)
	if !ok {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	noteID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid note id", http.StatusBadRequest)
		return
	}

	var (
		imageBytes []byte
		imageType  *string
	)
	err = a.db.QueryRowContext(r.Context(),
		`SELECT bond_image, bond_image_type FROM notes WHERE id = $1 AND user_id = $2`,
		noteID, userID,
	).Scan(&imageBytes, &imageType)
	if err != nil {
		http.Error(w, "image not found", http.StatusNotFound)
		return
	}
	if len(imageBytes) == 0 || imageType == nil {
		http.Error(w, "image not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", *imageType)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	io.Copy(w, bytes.NewReader(imageBytes))
}

func nullableBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
