package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/events"
	"temporal-edi-cloud/internal/store"
)

//go:embed web/index.html
var indexPage []byte

// maxRequestBytes is far more than any request of the page needs.
const maxRequestBytes = 4096

var errWorkflowNotFound = errors.New("workflow not found")

// Temporal is what the panel needs from the Temporal client.
type Temporal interface {
	// StartRetailer starts the retailer workflow of a new order.
	StartRetailer(ctx context.Context, order contract.RetailerStart) error
	// SignalDecision sends a decision to the supplier workflow of an order. It
	// returns errWorkflowNotFound when no such workflow is running.
	SignalDecision(ctx context.Context, orderNumber string, decision contract.SupplierDecision) error
}

// Config is the configuration shared by the API and the page.
type Config struct {
	InstanceID     string `json:"instanceId"`
	RefreshSeconds int    `json:"refreshSeconds"`
	TemporalUIURL  string `json:"temporalUiUrl"`
}

// Server is the HTTP API of the panel. It keeps no state of its own: the page is
// built from the timeline events and the files of the current instance.
type Server struct {
	config   Config
	objects  store.ObjectStore
	events   *events.Log
	temporal Temporal
	now      func() time.Time
}

// NewServer returns the panel of one lab instance.
func NewServer(config Config, objects store.ObjectStore, temporal Temporal) *Server {
	return &Server{config: config, objects: objects, events: events.NewLog(objects), temporal: temporal, now: time.Now}
}

// Handler returns the routes of the panel.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("POST /api/orders", s.createOrder)
	mux.HandleFunc("POST /api/orders/{po}/decision", s.decide)
	mux.HandleFunc("POST /api/broken", s.sendBrokenFile)
	mux.HandleFunc("GET /api/files", s.showFile)
	mux.HandleFunc("POST /api/files/resend", s.resendFile)
	// Another web site open in the same browser must not be able to post here.
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *Server) page(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(indexPage)
}

// orderView is what the page shows about one order, derived from its events.
type orderView struct {
	OrderNumber string `json:"orderNumber"`
	// Summary describes what was ordered.
	Summary        string `json:"summary,omitempty"`
	RetailerStatus string `json:"retailerStatus,omitempty"`
	// Reminder is the text of the reminder alert, if one was raised.
	Reminder         string `json:"reminder,omitempty"`
	SupplierStatus   string `json:"supplierStatus,omitempty"`
	AwaitingDecision bool   `json:"awaitingDecision"`
	// OrderedQuantity is the quantity the supplier is asked to decide on.
	OrderedQuantity int `json:"orderedQuantity"`
}

type fileView struct {
	Key         string                `json:"key"`
	Type        contract.DocumentType `json:"type"`
	FileName    string                `json:"fileName"`
	OrderNumber string                `json:"orderNumber,omitempty"`
}

type deadLetterView struct {
	Time time.Time `json:"time"`
	Key  string    `json:"key"`
}

type stateView struct {
	Config      Config           `json:"config"`
	Events      []contract.Event `json:"events"`
	Orders      []orderView      `json:"orders"`
	Files       []fileView       `json:"files"`
	DeadLetters []deadLetterView `json:"deadLetters"`
}

// deriveOrders folds the timeline into one view per order, in order of first
// appearance.
func deriveOrders(timeline []contract.Event) []orderView {
	type progress struct {
		view            orderView
		asked, answered bool
		outcome         string
	}
	byNumber := map[string]*progress{}
	var numbers []string
	for _, event := range timeline {
		if event.OrderNumber == "" {
			continue
		}
		order := byNumber[event.OrderNumber]
		if order == nil {
			order = &progress{view: orderView{OrderNumber: event.OrderNumber}}
			byNumber[event.OrderNumber] = order
			numbers = append(numbers, event.OrderNumber)
		}
		switch event.Source {
		case contract.SourceRetailer:
			order.view.RetailerStatus = event.Message
			switch event.Type {
			case contract.EventOrderCreated:
				order.view.Summary = event.Message
			case contract.EventReminderAlert:
				order.view.Reminder = event.Message
			case contract.EventOutcome:
				order.outcome = event.Message
			}
		case contract.SourceSupplier:
			order.view.SupplierStatus = event.Message
			switch event.Type {
			case contract.EventAwaitingDecision:
				order.asked = true
				if event.Quantity != nil {
					order.view.OrderedQuantity = *event.Quantity
				}
			case contract.EventDecisionReceived, contract.EventDecisionExpired,
				contract.EventAutoRejected, contract.EventFileWritten:
				order.answered = true
			}
		}
	}
	orders := make([]orderView, 0, len(numbers))
	for _, number := range numbers {
		order := byNumber[number]
		// The outcome is final: later entries about repeated files do not hide it.
		if order.outcome != "" {
			order.view.RetailerStatus = order.outcome
		}
		order.view.AwaitingDecision = order.asked && !order.answered
		orders = append(orders, order.view)
	}
	return orders
}

// filePrefixes are the only places the panel reads or rewrites files: the EDI
// files of the current instance.
func (s *Server) filePrefixes() []string {
	return []string{
		contract.PurchaseOrderPrefix(s.config.InstanceID),
		contract.AcknowledgmentPrefix(s.config.InstanceID),
	}
}

func (s *Server) allowedKey(key string) bool {
	return slices.ContainsFunc(s.filePrefixes(), func(prefix string) bool {
		name, found := strings.CutPrefix(key, prefix)
		return found && name != "" && !strings.Contains(name, "/")
	})
}

func (s *Server) listFiles(ctx context.Context) ([]fileView, error) {
	files := []fileView{}
	for _, prefix := range s.filePrefixes() {
		keys, err := s.objects.List(ctx, prefix)
		if err != nil {
			return nil, fmt.Errorf("list the files: %w", err)
		}
		for _, key := range keys {
			parsed, err := contract.ParseFileKey(key)
			if err != nil {
				continue // not a file written by the lab
			}
			files = append(files, fileView{Key: key, Type: parsed.Type, FileName: parsed.FileName, OrderNumber: parsed.OrderNumber})
		}
	}
	return files, nil
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	timeline, err := s.events.List(r.Context(), s.config.InstanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	files, err := s.listFiles(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	deadLetters := []deadLetterView{}
	for _, event := range timeline {
		if event.Type == contract.EventDeadLettered {
			deadLetters = append(deadLetters, deadLetterView{Time: event.Time, Key: event.Key})
		}
	}
	writeJSON(w, http.StatusOK, stateView{
		Config:      s.config,
		Events:      timeline,
		Orders:      deriveOrders(timeline),
		Files:       files,
		DeadLetters: deadLetters,
	})
}

func (s *Server) createOrder(w http.ResponseWriter, r *http.Request) {
	var request struct {
		SKU string `json:"sku"`
		// The supplier reads the quantity as a 32-bit Java int.
		Quantity *int32 `json:"quantity"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	if !contract.ValidSKU(request.SKU) {
		writeError(w, http.StatusBadRequest, "the SKU is required and must not contain *, ~, > or line breaks")
		return
	}
	// Any whole number is accepted, so that the automatic rejection of the
	// supplier can be demonstrated.
	if request.Quantity == nil {
		writeError(w, http.StatusBadRequest, "the quantity is required")
		return
	}
	order := contract.RetailerStart{
		OrderNumber: contract.NewOrderNumber(s.now()),
		SKU:         request.SKU,
		Quantity:    int(*request.Quantity),
	}
	if err := s.temporal.StartRetailer(r.Context(), order); err != nil {
		writeError(w, http.StatusBadGateway, "start the retailer workflow: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"orderNumber": order.OrderNumber})
}

func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	number := r.PathValue("po")
	if !contract.ValidOrderNumber(number) {
		writeError(w, http.StatusBadRequest, "invalid order number")
		return
	}
	var decision contract.SupplierDecision
	if !readJSON(w, r, &decision) {
		return
	}
	switch decision.Decision {
	case contract.DecisionAccept, contract.DecisionReject:
		decision.Quantity = 0
	case contract.DecisionAcceptWithChanges:
	default:
		writeError(w, http.StatusBadRequest, "unknown decision")
		return
	}

	timeline, err := s.events.List(r.Context(), s.config.InstanceID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	orders := deriveOrders(timeline)
	i := slices.IndexFunc(orders, func(order orderView) bool { return order.OrderNumber == number })
	if i < 0 || !orders[i].AwaitingDecision {
		writeError(w, http.StatusConflict, "the order is not awaiting a decision")
		return
	}
	ordered := orders[i].OrderedQuantity
	if decision.Decision == contract.DecisionAcceptWithChanges && (decision.Quantity <= 0 || decision.Quantity >= ordered) {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("the accepted quantity must be greater than 0 and less than the ordered %d", ordered))
		return
	}

	// The supplier workflow records the decision in the timeline itself.
	switch err := s.temporal.SignalDecision(r.Context(), number, decision); {
	case errors.Is(err, errWorkflowNotFound):
		writeError(w, http.StatusConflict, "the supplier workflow is no longer waiting")
	case err != nil:
		writeError(w, http.StatusBadGateway, "signal the supplier workflow: "+err.Error())
	default:
		writeJSON(w, http.StatusAccepted, map[string]string{"orderNumber": number})
	}
}

// sendBrokenFile puts a file that is not X12 on the path of the 850, to show how
// an unusable message ends in the dead-letter queue.
func (s *Server) sendBrokenFile(w http.ResponseWriter, r *http.Request) {
	// The time is taken before the write, so that this entry comes before what
	// happens to the file.
	now := s.now()
	key := contract.NewBrokenFileKey(s.config.InstanceID, now)
	content := []byte("THIS IS NOT AN X12 DOCUMENT\nDeliberately broken file: " + key + "\n")
	if err := s.objects.Put(r.Context(), key, content); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if err := s.record(r.Context(), now, contract.EventBrokenFileSent, "", key, "Broken file sent on the 850 path"); err != nil {
		writeError(w, http.StatusBadGateway, "the file was sent, but "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"key": key})
}

// readFile returns a file of the current instance, answering the request itself
// when it cannot.
func (s *Server) readFile(w http.ResponseWriter, r *http.Request, key string) ([]byte, bool) {
	if !s.allowedKey(key) {
		writeError(w, http.StatusForbidden, "not an EDI file of the current instance")
		return nil, false
	}
	content, err := s.objects.Get(r.Context(), key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "no such file")
	case err != nil:
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		return content, true
	}
	return nil, false
}

func (s *Server) showFile(w http.ResponseWriter, r *http.Request) {
	content, ok := s.readFile(w, r, r.URL.Query().Get("key"))
	if !ok {
		return
	}
	// Plain text that the browser must not reinterpret as anything else.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(content)
}

// resendFile rewrites a file with the same bytes under the same key, which makes
// S3 send a new notification: a repeated delivery on demand.
func (s *Server) resendFile(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Key string `json:"key"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	content, ok := s.readFile(w, r, request.Key)
	if !ok {
		return
	}
	now := s.now()
	if err := s.objects.Put(r.Context(), request.Key, content); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	// A broken file has no order number.
	parsed, _ := contract.ParseFileKey(request.Key)
	if err := s.record(r.Context(), now, contract.EventFileResent, parsed.OrderNumber, request.Key, "Same file sent again"); err != nil {
		writeError(w, http.StatusBadGateway, "the file was sent, but "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"key": request.Key})
}

// record adds a panel event. Every user action is a new event.
func (s *Server) record(ctx context.Context, at time.Time, eventType, orderNumber, key, message string) error {
	err := s.events.Write(ctx, s.config.InstanceID, contract.Event{
		ID:          contract.SourcePanel + "-" + eventType + "-" + rand.Text(),
		Time:        at.UTC(),
		Source:      contract.SourcePanel,
		Type:        eventType,
		Message:     message,
		OrderNumber: orderNumber,
		Key:         key,
	})
	if err != nil {
		return fmt.Errorf("the timeline entry was not recorded: %w", err)
	}
	return nil
}

// readJSON decodes a request body, answering the request itself when it cannot.
func readJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes)).Decode(target); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write the response: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
