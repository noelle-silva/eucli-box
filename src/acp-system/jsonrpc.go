package acpsystem

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
)

type rpcHandler interface {
	HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, error)
	HandleNotification(ctx context.Context, method string, params json.RawMessage)
}

type rpcOutgoingResult struct {
	result json.RawMessage
	err    error
}

type rpcConn struct {
	transport Transport
	handler   rpcHandler

	nextID atomic.Int64

	connCtx    context.Context
	connCancel context.CancelFunc

	mu               sync.Mutex
	pendingOutgoing  map[string]chan rpcOutgoingResult
	inflightIncoming map[string]context.CancelFunc
	wg               sync.WaitGroup
}

func newRPCConn(transport Transport, handler rpcHandler) *rpcConn {
	return &rpcConn{
		transport:        transport,
		handler:          handler,
		pendingOutgoing:  make(map[string]chan rpcOutgoingResult),
		inflightIncoming: make(map[string]context.CancelFunc),
	}
}

func (c *rpcConn) Serve(ctx context.Context) error {
	c.connCtx, c.connCancel = context.WithCancel(ctx)
	defer c.connCancel()

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = c.transport.Close()
		case <-stopWatch:
		}
	}()
	defer close(stopWatch)

	var readErr error
	for {
		raw, err := c.transport.ReadMessage(c.connCtx)
		if err != nil {
			readErr = err
			break
		}
		c.dispatchRaw(raw)
	}

	c.connCancel()
	c.failAllPendingOutgoing(io.EOF)
	c.wg.Wait()

	if errors.Is(readErr, io.EOF) || ctx.Err() != nil {
		return nil
	}
	return readErr
}

func (c *rpcConn) dispatchRaw(raw []byte) {
	var msg RPCMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		_ = c.writeError(json.RawMessage("null"), &RPCError{
			Code:    ErrCodeParseError,
			Message: fmt.Sprintf("parse error: %v", err),
		})
		return
	}
	if isRPCResponse(msg) {
		c.handleIncomingResponse(msg)
		return
	}
	if msg.Method == "" {
		if rpcIDPresent(msg.ID) {
			_ = c.writeError(msg.ID, &RPCError{Code: ErrCodeInvalidRequest, Message: "missing method"})
		}
		return
	}
	if !rpcIDPresent(msg.ID) {
		c.handleIncomingNotification(msg)
		return
	}
	c.handleIncomingRequest(msg)
}

func (c *rpcConn) handleIncomingResponse(msg RPCMessage) {
	key := normalizeRPCID(msg.ID)
	c.mu.Lock()
	ch, ok := c.pendingOutgoing[key]
	if ok {
		delete(c.pendingOutgoing, key)
	}
	c.mu.Unlock()
	if !ok {
		return
	}
	if msg.Error != nil {
		ch <- rpcOutgoingResult{err: msg.Error}
		return
	}
	ch <- rpcOutgoingResult{result: msg.Result}
}

func (c *rpcConn) handleIncomingNotification(msg RPCMessage) {
	if msg.Method == MethodProtocolCancelRequest {
		var params CancelRequestParams
		if err := json.Unmarshal(msg.Params, &params); err == nil && rpcIDPresent(params.RequestID) {
			c.cancelIncomingRequest(params.RequestID)
		}
		return
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.handler.HandleNotification(c.connCtx, msg.Method, msg.Params)
	}()
}

func (c *rpcConn) handleIncomingRequest(msg RPCMessage) {
	reqKey := normalizeRPCID(msg.ID)
	reqCtx, reqCancel := context.WithCancel(c.connCtx)

	c.mu.Lock()
	c.inflightIncoming[reqKey] = reqCancel
	c.mu.Unlock()

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() {
			reqCancel()
			c.mu.Lock()
			delete(c.inflightIncoming, reqKey)
			c.mu.Unlock()
		}()

		result, err := c.handler.HandleRequest(reqCtx, msg.Method, msg.Params)
		if err != nil {
			_ = c.writeError(msg.ID, toRPCError(err))
			return
		}
		_ = c.writeResult(msg.ID, result)
	}()
}

func (c *rpcConn) cancelIncomingRequest(id json.RawMessage) {
	key := normalizeRPCID(id)
	c.mu.Lock()
	cancel, ok := c.inflightIncoming[key]
	c.mu.Unlock()
	if ok {
		cancel()
	}
}

func (c *rpcConn) SendNotification(ctx context.Context, method string, params any) error {
	rawParams, err := marshalOptionalJSON(params)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(RPCMessage{
		JSONRPC: "2.0",
		Method:  method,
		Params:  rawParams,
	})
	if err != nil {
		return err
	}
	return c.transport.WriteMessage(ctx, payload)
}

func (c *rpcConn) SendRequest(ctx context.Context, method string, params any) (json.RawMessage, error) {
	rawParams, err := marshalOptionalJSON(params)
	if err != nil {
		return nil, err
	}
	idNum := c.nextID.Add(1)
	idRaw := json.RawMessage(strconv.FormatInt(idNum, 10))
	key := normalizeRPCID(idRaw)
	respCh := make(chan rpcOutgoingResult, 1)

	c.mu.Lock()
	c.pendingOutgoing[key] = respCh
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pendingOutgoing, key)
		c.mu.Unlock()
	}()

	payload, err := json.Marshal(RPCMessage{
		JSONRPC: "2.0",
		ID:      idRaw,
		Method:  method,
		Params:  rawParams,
	})
	if err != nil {
		return nil, err
	}
	if err := c.transport.WriteMessage(ctx, payload); err != nil {
		return nil, err
	}

	select {
	case res := <-respCh:
		return res.result, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.connCtx.Done():
		return nil, c.connCtx.Err()
	}
}

func (c *rpcConn) writeResult(id json.RawMessage, result any) error {
	rawResult, err := marshalOptionalJSON(result)
	if err != nil {
		return c.writeError(id, &RPCError{Code: ErrCodeInternalError, Message: err.Error()})
	}
	if len(rawResult) == 0 {
		rawResult = json.RawMessage("{}")
	}
	payload, err := json.Marshal(RPCMessage{
		JSONRPC: "2.0",
		ID:      id,
		Result:  rawResult,
	})
	if err != nil {
		return err
	}
	return c.transport.WriteMessage(c.connCtx, payload)
}

func (c *rpcConn) writeError(id json.RawMessage, rpcErr *RPCError) error {
	payload, err := json.Marshal(RPCMessage{
		JSONRPC: "2.0",
		ID:      id,
		Error:   rpcErr,
	})
	if err != nil {
		return err
	}
	return c.transport.WriteMessage(c.connCtx, payload)
}

func (c *rpcConn) failAllPendingOutgoing(err error) {
	c.mu.Lock()
	pending := c.pendingOutgoing
	c.pendingOutgoing = make(map[string]chan rpcOutgoingResult)
	c.mu.Unlock()

	for _, ch := range pending {
		select {
		case ch <- rpcOutgoingResult{err: err}:
		default:
		}
	}
}

func isRPCResponse(msg RPCMessage) bool {
	return msg.Method == "" && rpcIDPresent(msg.ID) && (len(msg.Result) > 0 || msg.Error != nil)
}

func rpcIDPresent(id json.RawMessage) bool {
	trimmed := bytes.TrimSpace(id)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func normalizeRPCID(id json.RawMessage) string {
	trimmed := bytes.TrimSpace(id)
	var v any
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return string(trimmed)
	}
	normalized, err := json.Marshal(v)
	if err != nil {
		return string(trimmed)
	}
	return string(normalized)
}

func marshalOptionalJSON(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

func toRPCError(err error) *RPCError {
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) && rpcErr != nil {
		return rpcErr
	}
	if errors.Is(err, context.Canceled) {
		return &RPCError{Code: ErrCodeRequestCancelled, Message: "request cancelled"}
	}
	return &RPCError{Code: ErrCodeInternalError, Message: err.Error()}
}
