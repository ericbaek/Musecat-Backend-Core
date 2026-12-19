package game

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"

	arcadeinternal "github.com/ericbaek/musecat-backend-core/handlers/arcade/internal"
	"github.com/ericbaek/musecat-backend-core/service/xp"
)

// ErrGameStateConflict is returned when base_state_id does not match the current game_v2 batch.
var ErrGameStateConflict = errors.New("game state conflict")

type PriceItem struct {
	Title       any      `json:"title,omitempty"`
	Value       *float32 `json:"value"`
	PaseliValue *float32 `json:"paseli_value,omitempty"`
	ModeKey     *string  `json:"mode_key,omitempty"`
	Represent   *bool    `json:"represent,omitempty"`
}
type Price struct {
	Currency   string      `json:"currency"`
	Type       string      `json:"type"`
	List       []PriceItem `json:"list"`
	Accept     []string    `json:"accept"`
	CustomList []string    `json:"-"`
}

// CustomList is the current custom wire format; List retains legacy object
// prices so historical snapshots and rollback keep their original shape.
func (p Price) MarshalJSON() ([]byte, error) {
	type alias Price
	if p.CustomList == nil {
		return json.Marshal(alias(p))
	}
	return json.Marshal(struct {
		Currency string   `json:"currency"`
		Type     string   `json:"type"`
		List     []string `json:"list"`
		Accept   []string `json:"accept"`
	}{p.Currency, p.Type, p.CustomList, p.Accept})
}

func (p *Price) UnmarshalJSON(data []byte) error {
	var wire struct {
		Currency string          `json:"currency"`
		Type     string          `json:"type"`
		List     json.RawMessage `json:"list"`
		Accept   []string        `json:"accept"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*p = Price{Currency: wire.Currency, Type: wire.Type, Accept: wire.Accept}
	if string(wire.List) == "null" || len(wire.List) == 0 {
		return nil
	}
	var lines []string
	if err := json.Unmarshal(wire.List, &lines); err == nil {
		if wire.Type != "custom" && wire.Type != "custom_v2" && len(lines) > 0 {
			return fmt.Errorf("only custom prices accept strings")
		}
		if wire.Type == "custom" || wire.Type == "custom_v2" {
			p.CustomList = lines
			return nil
		}
	}
	return json.Unmarshal(wire.List, &p.List)
}

// ID is an arcade_game_id id. It is intentionally stable across revisions.
// Game is a game_series_version id and may change only within the same series.
type GameAtomInput struct {
	ID string `json:"id,omitempty"`
	// idProvided distinguishes an omitted add id from an explicit null/empty id.
	idProvided bool
	// preservePrice keeps the stored price when a modify omits it.
	preservePrice bool
	// PrevID is legacy internal-only log input. API v2 does not decode it.
	PrevID   string    `json:"-"`
	Game     string    `json:"game"`
	Cabinet  string    `json:"cabinet,omitempty"`
	Location string    `json:"location"`
	Quantity int       `json:"quantity"`
	Price    Price     `json:"price"`
	Tag      []TagItem `json:"tag"`
	RawPrice any       `json:"-"`
	RawTag   any       `json:"-"`
}

func (g *GameAtomInput) UnmarshalJSON(data []byte) error {
	type gameAtomInputAlias GameAtomInput
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var decoded gameAtomInputAlias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*g = GameAtomInput(decoded)
	_, g.idProvided = fields["id"]
	_, priceProvided := fields["price"]
	g.preservePrice = !priceProvided
	return nil
}

type UpdateArcadeGameBody struct {
	Arcade      string          `json:"arcade"`
	BaseStateID string          `json:"base_state_id"`
	Games       []GameAtomInput `json:"games"`
	// Only delta materialization marks untouched revisions for preservation.
	preservedEntries map[string]struct{}
}

// UpdateArcadeGameDeltaBody is the public request contract. The internal
// UpdateArcadeGameBody remains a complete-state representation for immutable
// batch creation and for non-HTTP callers such as campaign and bulk updates.
type UpdateArcadeGameDeltaBody struct {
	Arcade      string          `json:"arcade"`
	BaseStateID string          `json:"base_state_id"`
	Add         []GameAtomInput `json:"add"`
	Modify      []GameAtomInput `json:"modify"`
	Remove      []string        `json:"remove"`
}

func parseUpdateGameBody(re *core.RequestEvent) (UpdateArcadeGameDeltaBody, error) {
	var wire struct {
		Arcade      string           `json:"arcade"`
		BaseStateID string           `json:"base_state_id"`
		Add         *[]GameAtomInput `json:"add"`
		Modify      *[]GameAtomInput `json:"modify"`
		Remove      *[]string        `json:"remove"`
	}
	if err := json.NewDecoder(re.Request.Body).Decode(&wire); err != nil {
		return UpdateArcadeGameDeltaBody{}, err
	}
	if wire.Add == nil || wire.Modify == nil || wire.Remove == nil {
		return UpdateArcadeGameDeltaBody{}, fmt.Errorf("add, modify, and remove are required arrays")
	}
	return UpdateArcadeGameDeltaBody{
		Arcade:      wire.Arcade,
		BaseStateID: wire.BaseStateID,
		Add:         *wire.Add,
		Modify:      *wire.Modify,
		Remove:      *wire.Remove,
	}, nil
}

func NormalizePriceForRead(p Price) Price {
	p.Currency = strings.TrimSpace(p.Currency)
	if err := ValidatePriceType(strings.TrimSpace(p.Type)); err != nil {
		p.Type = string(PriceTypeCustom)
	}
	if p.List == nil {
		p.List = []PriceItem{}
	}
	if p.Accept == nil {
		p.Accept = []string{}
	}
	return p
}
func NormalizePriceForStorage(p Price) Price {
	p.Currency = strings.TrimSpace(p.Currency)
	p.Type = strings.TrimSpace(p.Type)
	if p.CustomList != nil {
		lines := make([]string, 0, len(p.CustomList))
		for _, line := range p.CustomList {
			if line = strings.TrimSpace(line); line != "" {
				lines = append(lines, line)
			}
		}
		p.CustomList = lines
	}
	for i := range p.List {
		if title, ok := p.List[i].Title.(string); ok {
			p.List[i].Title = strings.TrimSpace(title)
		}
		if p.List[i].ModeKey != nil {
			v := strings.TrimSpace(*p.List[i].ModeKey)
			p.List[i].ModeKey = &v
		}
	}
	if p.Accept == nil {
		p.Accept = []string{}
	} else {
		for i := range p.Accept {
			p.Accept[i] = strings.TrimSpace(p.Accept[i])
		}
	}
	return p
}

// normalizePriceForComparison collapses equivalent wire/storage shapes before
// comparing prices or writing them into a changelog snapshot. In particular,
// the frontend sends represent:false while older revisions may omit it.
func normalizePriceForComparison(raw any) any {
	if raw == nil {
		return nil
	}

	encoded, err := json.Marshal(raw)
	if err != nil {
		return raw
	}
	var price Price
	if err := json.Unmarshal(encoded, &price); err != nil {
		return raw
	}

	price = NormalizePriceForStorage(price)
	if price.List == nil {
		price.List = []PriceItem{}
	}
	for i := range price.List {
		if title, ok := price.List[i].Title.(string); ok && strings.TrimSpace(title) == "" {
			price.List[i].Title = nil
		}
		if price.List[i].ModeKey != nil && strings.TrimSpace(*price.List[i].ModeKey) == "" {
			price.List[i].ModeKey = nil
		}
		if price.List[i].Represent == nil {
			represent := false
			price.List[i].Represent = &represent
		}
	}
	return price
}

func gamePriceForComparison(g GameAtomInput) any {
	price := any(g.RawPrice)
	if price == nil && !g.preservePrice {
		price = g.Price
	}
	return normalizePriceForComparison(price)
}

func NormalizeTagForStorage(tags any) any { return arcadeinternal.NormalizeGameTagPayload(tags) }

func validatePrice(p Price) error {
	if strings.TrimSpace(p.Currency) == "" {
		return fmt.Errorf("price.currency is required")
	}
	if strings.TrimSpace(p.Type) == "" {
		return fmt.Errorf("price.type is required")
	}
	if err := ValidatePriceType(p.Type); err != nil {
		return err
	}
	if p.CustomList != nil {
		if p.Type != "custom" && p.Type != "custom_v2" {
			return fmt.Errorf("only custom prices accept strings")
		}
		for i, line := range p.CustomList {
			if strings.TrimSpace(line) == "" {
				return fmt.Errorf("price.list[%d] must not be blank", i)
			}
		}
		return ValidatePriceAccept(p.Accept)
	}
	if p.Type == "custom_v2" {
		return fmt.Errorf("custom_v2 price.list must be a string array")
	}
	if len(p.List) == 0 {
		return fmt.Errorf("price.list must have at least 1 item")
	}
	for i, it := range p.List {
		if it.PaseliValue != nil {
			acceptsPaseli := false
			for _, method := range p.Accept {
				if method == "PASELI" {
					acceptsPaseli = true
				}
			}
			if *it.PaseliValue <= 0 || p.Type == "free" || p.Type == "custom_v2" || p.Currency != "JPY" || !acceptsPaseli {
				return fmt.Errorf("price.list[%d].paseli_value requires a positive JPY numeric amount and PASELI acceptance", i)
			}
		}
		switch it.Title.(type) {
		case nil, string, float64:
		default:
			return fmt.Errorf("price.list[%d].title must be a string or number", i)
		}
		if it.Value != nil && *it.Value <= 0 {
			return fmt.Errorf("price.list[%d].value must be > 0 or null", i)
		}
	}
	return ValidatePriceAccept(p.Accept)
}

func validateGameAtomFields(label string, g *GameAtomInput) error {
	g.ID, g.Game, g.Cabinet = strings.TrimSpace(g.ID), strings.TrimSpace(g.Game), strings.TrimSpace(g.Cabinet)
	if g.Game == "" {
		return fmt.Errorf("%s.game is required", label)
	}
	if g.Quantity <= 0 {
		return fmt.Errorf("%s.quantity must be > 0", label)
	}
	price := g.Price
	if g.RawPrice != nil && !g.preservePrice {
		encoded, err := json.Marshal(g.RawPrice)
		if err != nil {
			return fmt.Errorf("%s.price is invalid", label)
		}
		if err := json.Unmarshal(encoded, &price); err != nil {
			return fmt.Errorf("%s.price is invalid", label)
		}
	}
	if err := validatePrice(price); !g.preservePrice && err != nil {
		return fmt.Errorf("%s.%v", label, err)
	}
	tags := g.Tag
	if g.RawTag != nil {
		encoded, err := json.Marshal(g.RawTag)
		if err != nil {
			return fmt.Errorf("%s.tag is invalid", label)
		}
		if err := json.Unmarshal(encoded, &tags); err != nil {
			return fmt.Errorf("%s.tag is invalid", label)
		}
	}
	if err := ValidateTagItems(tags); err != nil {
		return fmt.Errorf("%s.%v", label, err)
	}
	return nil
}

func validateUpdateGameBody(body *UpdateArcadeGameBody) error {
	body.Arcade, body.BaseStateID = strings.TrimSpace(body.Arcade), strings.TrimSpace(body.BaseStateID)
	if body.Arcade == "" {
		return fmt.Errorf("arcade is required")
	}
	seenEntries, seenVersions := map[string]struct{}{}, map[string]struct{}{}
	for i := range body.Games {
		g := &body.Games[i]
		if _, preserved := body.preservedEntries[g.ID]; !preserved {
			if err := validateGameAtomFields(fmt.Sprintf("games[%d]", i), g); err != nil {
				return err
			}
		}
		versionKey := g.Game + "\x00" + g.Cabinet
		if _, ok := seenVersions[versionKey]; ok {
			return fmt.Errorf("games[%d].game and cabinet duplicate an active revision", i)
		}
		seenVersions[versionKey] = struct{}{}
		if g.ID != "" {
			if _, ok := seenEntries[g.ID]; ok {
				return fmt.Errorf("games[%d].id is duplicated", i)
			}
			seenEntries[g.ID] = struct{}{}
		}
	}
	return nil
}

func validateUpdateGameDeltaBody(body *UpdateArcadeGameDeltaBody) error {
	body.Arcade, body.BaseStateID = strings.TrimSpace(body.Arcade), strings.TrimSpace(body.BaseStateID)
	if body.Arcade == "" {
		return fmt.Errorf("arcade is required")
	}
	if len(body.Add) == 0 && len(body.Modify) == 0 && len(body.Remove) == 0 {
		return fmt.Errorf("at least one add, modify, or remove item is required")
	}

	seenModify, seenRemove := map[string]struct{}{}, map[string]struct{}{}
	for i := range body.Add {
		g := &body.Add[i]
		if g.preservePrice {
			return fmt.Errorf("add[%d].price is required", i)
		}
		if g.idProvided || strings.TrimSpace(g.ID) != "" {
			return fmt.Errorf("add[%d].id must be omitted", i)
		}
		if err := validateGameAtomFields(fmt.Sprintf("add[%d]", i), g); err != nil {
			return err
		}
	}
	for i := range body.Modify {
		g := &body.Modify[i]
		g.ID = strings.TrimSpace(g.ID)
		if g.ID == "" {
			return fmt.Errorf("modify[%d].id is required", i)
		}
		if _, exists := seenModify[g.ID]; exists {
			return fmt.Errorf("modify[%d].id is duplicated", i)
		}
		seenModify[g.ID] = struct{}{}
		if err := validateGameAtomFields(fmt.Sprintf("modify[%d]", i), g); err != nil {
			return err
		}
	}
	for i := range body.Remove {
		body.Remove[i] = strings.TrimSpace(body.Remove[i])
		if body.Remove[i] == "" {
			return fmt.Errorf("remove[%d] is required", i)
		}
		if _, exists := seenRemove[body.Remove[i]]; exists {
			return fmt.Errorf("remove[%d] is duplicated", i)
		}
		if _, modifies := seenModify[body.Remove[i]]; modifies {
			return fmt.Errorf("remove[%d] conflicts with modify", i)
		}
		seenRemove[body.Remove[i]] = struct{}{}
	}
	return nil
}

type gameRequestValidationError struct {
	message string
}

func (e *gameRequestValidationError) Error() string { return e.message }

func (s gameSnapshot) materializeDelta(delta UpdateArcadeGameDeltaBody) (UpdateArcadeGameBody, error) {
	full := s.updateBody()
	indexByEntry := make(map[string]int, len(full.Games))
	full.preservedEntries = make(map[string]struct{}, len(full.Games))
	for i, g := range full.Games {
		indexByEntry[g.ID] = i
		full.preservedEntries[g.ID] = struct{}{}
	}
	for i, g := range delta.Modify {
		entryIndex, ok := indexByEntry[g.ID]
		if !ok {
			return UpdateArcadeGameBody{}, &gameRequestValidationError{message: fmt.Sprintf("modify[%d].id is not active", i)}
		}
		if g.preservePrice {
			g.RawPrice = full.Games[entryIndex].RawPrice
		}
		delete(full.preservedEntries, g.ID)
		full.Games[entryIndex] = g
	}

	removeSet := make(map[string]struct{}, len(delta.Remove))
	for i, id := range delta.Remove {
		if _, ok := indexByEntry[id]; !ok {
			return UpdateArcadeGameBody{}, &gameRequestValidationError{message: fmt.Sprintf("remove[%d] is not active", i)}
		}
		removeSet[id] = struct{}{}
	}
	if len(removeSet) > 0 {
		remaining := full.Games[:0]
		for _, g := range full.Games {
			if _, removed := removeSet[g.ID]; !removed {
				remaining = append(remaining, g)
			}
		}
		full.Games = remaining
	}
	// Inactive identities are selected once during persistence, with all
	// currently installed ids still reserved even when removed by this delta.
	full.Games = append(full.Games, delta.Add...)
	if err := validateUpdateGameBody(&full); err != nil {
		return UpdateArcadeGameBody{}, &gameRequestValidationError{message: err.Error()}
	}
	return full, nil
}

func revisionChanged(previous *core.Record, g GameAtomInput) bool {
	if previous == nil || previous.GetString("version") != g.Game || previous.GetString("cabinet") != g.Cabinet || previous.GetString("location") != g.Location || previous.GetInt("quantity") != g.Quantity {
		return true
	}
	price, tag := gamePriceForComparison(g), any(g.RawTag)
	if tag == nil {
		tag = NormalizeTagForStorage(g.Tag)
	}
	return !arcadeinternal.JSONValueEqual(normalizePriceForComparison(previous.Get("price")), price) || !arcadeinternal.JSONValueEqual(arcadeinternal.NormalizeGameTagPayload(previous.Get("tag")), NormalizeTagForStorage(tag))
}

// gameRevisionSnapshot is intentionally self-contained: the timeline can show
// a meaningful before/after diff even after catalog titles or later revisions
// change. The changelog row's `by` and `created` identify the editor and time.
func gameRevisionSnapshot(revision *core.Record) map[string]any {
	if revision == nil {
		return nil
	}
	return map[string]any{
		"version":  revision.GetString("version"),
		"cabinet":  revision.GetString("cabinet"),
		"location": revision.GetString("location"),
		"quantity": revision.GetInt("quantity"),
		"price":    normalizePriceForComparison(revision.Get("price")),
		"tag":      arcadeinternal.DecodeGameTagPayload(revision.Get("tag")),
	}
}

func versionSeries(app core.App, versionID string) (string, error) {
	rec, err := app.FindRecordById(arcadeinternal.CollectionGameSeriesVersion, versionID)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(rec.GetString("series")), nil
}

func updateArcadeGameTx(txApp core.App, body UpdateArcadeGameBody, createdBy string, validate bool, action, bulkID string) (string, error) {
	if validate {
		if err := validateUpdateGameBody(&body); err != nil {
			return "", err
		}
	}
	arcadeRec, err := txApp.FindRecordById(arcadeinternal.CollectionArcade, body.Arcade)
	if err != nil {
		return "", fmt.Errorf("arcade not found: %w", err)
	}
	snapshot, err := loadGameSnapshot(txApp, arcadeRec, body.BaseStateID)
	if err != nil {
		return "", err
	}
	result, err := snapshot.saveTx(txApp, body, createdBy, action, bulkID)
	if err != nil {
		return "", err
	}
	return result.StateTo, nil
}

// gameMutation is both the immutable v2 log and the source of changed entry
// ids for XP. The transaction does not deserialize a just-written audit row.
type gameMutation struct {
	Type      string             `json:"type"`
	Version   int                `json:"version"`
	StateFrom string             `json:"state_from"`
	StateTo   string             `json:"state_to"`
	Items     []gameMutationItem `json:"items"`
	Source    string             `json:"source,omitempty"`
	BulkID    string             `json:"bulk_id,omitempty"`
}

type gameMutationItem struct {
	EntryID    string         `json:"entry_id"`
	ChangeType string         `json:"change_type"`
	Before     map[string]any `json:"before"`
	After      map[string]any `json:"after"`
}

func (m *gameMutation) changedEntryIDs() []string {
	ids := make([]string, 0, len(m.Items))
	for _, item := range m.Items {
		if item.ChangeType != "unchanged" {
			ids = append(ids, item.EntryID)
		}
	}
	return ids
}

func (s gameSnapshot) saveTx(txApp core.App, body UpdateArcadeGameBody, createdBy, action, bulkID string) (*gameMutation, error) {
	createdBy = strings.TrimSpace(createdBy)
	if createdBy == "" {
		return nil, fmt.Errorf("createdBy is required")
	}
	previousByEntry := make(map[string]*core.Record, len(s.revisions))
	for _, row := range s.revisions {
		previousByEntry[row.GetString("entry")] = row
	}
	entryColl, err := txApp.FindCollectionByNameOrId(arcadeinternal.CollectionArcadeGameEntry)
	if err != nil {
		return nil, err
	}
	batchColl, err := txApp.FindCollectionByNameOrId(arcadeinternal.CollectionArcadeGameRevisionBatch)
	if err != nil {
		return nil, err
	}
	revisionColl, err := txApp.FindCollectionByNameOrId(arcadeinternal.CollectionArcadeGameRevision)
	if err != nil {
		return nil, err
	}
	batch := core.NewRecord(batchColl)
	batch.Set("arcade", body.Arcade)
	batch.Set("created_by", createdBy)
	batch.Set("reason", action)
	if err := txApp.Save(batch); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	reservedEntryIDs := make(map[string]struct{}, len(previousByEntry))
	for entryID := range previousByEntry {
		reservedEntryIDs[entryID] = struct{}{}
	}
	result := &gameMutation{
		Type: "game_diff", Version: 2, StateFrom: s.stateID, StateTo: batch.Id,
		Items: make([]gameMutationItem, 0, len(body.Games)),
	}
	if action == "bulk_version" {
		result.Source, result.BulkID = action, bulkID
	}
	for i, g := range body.Games {
		entryID := strings.TrimSpace(g.ID)
		_, preserved := body.preservedEntries[entryID]
		var versionSeriesID string
		var seriesErr error
		if !preserved {
			versionSeriesID, seriesErr = versionSeries(txApp, g.Game)
			if seriesErr != nil || versionSeriesID == "" {
				return nil, &gameRequestValidationError{message: fmt.Sprintf("games[%d].game not found", i)}
			}
			if g.Cabinet != "" {
				if _, cabinetErr := txApp.FindRecordById(arcadeinternal.CollectionGameCabinet, g.Cabinet); cabinetErr != nil {
					return nil, &gameRequestValidationError{message: fmt.Sprintf("games[%d].cabinet not found", i)}
				}
				if _, compatibilityErr := txApp.FindFirstRecordByFilter(
					arcadeinternal.CollectionGameSeriesVersionCabinet,
					"version={:version} && cabinet={:cabinet}",
					dbx.Params{"version": g.Game, "cabinet": g.Cabinet},
				); compatibilityErr != nil {
					return nil, &gameRequestValidationError{message: fmt.Sprintf("games[%d].cabinet is not supported by game version", i)}
				}
			}
		}
		if entryID == "" {
			entryID, err = findReusableGameEntryID(txApp, body.Arcade, versionSeriesID, g.Cabinet, s.stateID, reservedEntryIDs)
			if err != nil {
				return nil, err
			}
			if entryID == "" {
				entry := core.NewRecord(entryColl)
				entry.Set("arcade", body.Arcade)
				entry.Set("series", versionSeriesID)
				entry.Set("created_by", createdBy)
				if err := txApp.Save(entry); err != nil {
					return nil, err
				}
				entryID = entry.Id
			}
		} else {
			entry, err := txApp.FindRecordById(arcadeinternal.CollectionArcadeGameEntry, entryID)
			if err != nil {
				return nil, &gameRequestValidationError{message: fmt.Sprintf("games[%d].id not found", i)}
			}
			if entry.GetString("arcade") != body.Arcade {
				return nil, &gameRequestValidationError{message: fmt.Sprintf("games[%d].id does not belong to arcade", i)}
			}
			if !preserved && entry.GetString("series") != versionSeriesID {
				return nil, &gameRequestValidationError{message: fmt.Sprintf("games[%d].game must remain in the entry series", i)}
			}
		}
		reservedEntryIDs[entryID] = struct{}{}
		previous := previousByEntry[entryID]
		revision := core.NewRecord(revisionColl)
		revision.Set("batch", batch.Id)
		revision.Set("entry", entryID)
		revision.Set("version", g.Game)
		revision.Set("cabinet", g.Cabinet)
		revision.Set("location", g.Location)
		revision.Set("quantity", g.Quantity)
		if g.preservePrice || g.RawPrice != nil {
			revision.Set("price", g.RawPrice)
		} else {
			revision.Set("price", NormalizePriceForStorage(g.Price))
		}
		if g.RawTag != nil {
			revision.Set("tag", NormalizeTagForStorage(g.RawTag))
		} else {
			revision.Set("tag", NormalizeTagForStorage(g.Tag))
		}
		changed := revisionChanged(previous, g)
		if !changed {
			revision.Set("last_modified_at", previous.Get("last_modified_at"))
			revision.Set("last_modified_by", previous.GetString("last_modified_by"))
		} else {
			revision.Set("last_modified_at", now)
			revision.Set("last_modified_by", createdBy)
		}
		if err := txApp.Save(revision); err != nil {
			return nil, fmt.Errorf("create game revision %d: %w", i, err)
		}
		kind := "updated"
		if previous == nil {
			kind = "added"
		} else if !changed {
			kind = "unchanged"
		}
		result.Items = append(result.Items, gameMutationItem{
			EntryID: entryID, ChangeType: kind,
			Before: gameRevisionSnapshot(previous), After: gameRevisionSnapshot(revision),
		})
		delete(previousByEntry, entryID)
	}
	for _, previous := range s.revisions {
		entryID := previous.GetString("entry")
		if _, removed := previousByEntry[entryID]; removed {
			result.Items = append(result.Items, gameMutationItem{
				EntryID: entryID, ChangeType: "deleted", Before: gameRevisionSnapshot(previous),
			})
		}
	}
	if err := arcadeinternal.UpdateArcadeFieldsTxWithLogs(txApp, s.arcadeID, map[string]any{"game_v2": batch.Id}, map[string]any{"game": result}, createdBy); err != nil {
		return nil, err
	}
	return result, nil
}

func UpdateArcadeGameTx(txApp core.App, body UpdateArcadeGameBody, createdBy string) (string, error) {
	return updateArcadeGameTx(txApp, body, createdBy, true, "edit", "")
}
func UpdateArcadeGameTxFromExistingAtoms(txApp core.App, body UpdateArcadeGameBody, createdBy string, action string) (string, error) {
	return updateArcadeGameTx(txApp, body, createdBy, false, action, "")
}

// BulkUpdateArcadeGameTx writes a per-arcade immutable game revision while
// associating every row produced by one administrative request with bulkID.
func BulkUpdateArcadeGameTx(txApp core.App, body UpdateArcadeGameBody, createdBy, bulkID string) (string, error) {
	return updateArcadeGameTx(txApp, body, createdBy, false, "bulk_version", bulkID)
}

func UpdateArcadeGame(re *core.RequestEvent) error {
	delta, err := parseUpdateGameBody(re)
	if err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "invalid JSON body", "details": err.Error()})
	}
	if err := validateUpdateGameDeltaBody(&delta); err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "validation failed", "details": err.Error()})
	}
	var stateID string
	var materialized UpdateArcadeGameBody
	var xpFeedback xp.ExpFeedback
	if err := re.App.RunInTransaction(func(txApp core.App) error {
		arcadeRec, findErr := txApp.FindRecordById(arcadeinternal.CollectionArcade, delta.Arcade)
		if findErr != nil {
			return fmt.Errorf("arcade not found: %w", findErr)
		}
		if !arcadeinternal.CanWriteArcade(txApp, re.Auth, arcadeRec) {
			return arcadeinternal.ErrArcadeWriteForbidden
		}
		base, expErr := xp.LoadCurrentExp(txApp, re.Auth.Id)
		if expErr != nil {
			return expErr
		}
		snapshot, err := loadGameSnapshot(txApp, arcadeRec, delta.BaseStateID)
		if err != nil {
			return err
		}
		materialized, err = snapshot.materializeDelta(delta)
		if err != nil {
			return err
		}
		result, err := snapshot.saveTx(txApp, materialized, re.Auth.Id, "edit", "")
		if err != nil {
			return err
		}
		stateID = result.StateTo
		current := base
		if arcadeRec.GetBool("public") {
			current, _, err = xp.AwardArcadeGameEditExpTx(txApp, re.Auth.Id, delta.Arcade, result.changedEntryIDs(), base, time.Now().UTC())
			if err != nil {
				return err
			}
		}
		xpFeedback = xp.BuildExpFeedback(base, current)
		return nil
	}); err != nil {
		if errors.Is(err, arcadeinternal.ErrArcadeWriteForbidden) {
			return re.JSON(http.StatusForbidden, map[string]any{"error": err.Error()})
		}
		status := http.StatusBadGateway
		var validationErr *gameRequestValidationError
		if errors.As(err, &validationErr) {
			status = http.StatusBadRequest
		} else if errors.Is(err, ErrGameStateConflict) {
			status = http.StatusConflict
		}
		return re.JSON(status, map[string]any{"error": "game update failed", "details": err.Error()})
	}
	gameValue, ok := arcadeinternal.BuildExpandedGameValue(re.App, stateID)
	if !ok {
		gameValue = map[string]any{"id": stateID, "items": []map[string]any{}}
	}
	return re.JSON(http.StatusOK, map[string]any{"arcade": delta.Arcade, "game": gameValue, "count": len(materialized.Games), "xp_feedback": xpFeedback})
}
