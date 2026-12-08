// Package xxl speaks the public XXL-JOB HTTP contract.
//
// 2.x executors use POST /run, a JSON-array callback, and the historical
// spelling logDateTim. xxl-job-core 3.5.0 uses POST /trigger, a callbackList
// object, logDateTime, response field data, and the XXL-JOB-APPNAME header.
// This package accepts both callback shapes and does not vendor xxl-job-core.
package xxl

import (
	"encoding/json"
	"errors"
)

const (
	CodeSuccess = 200
	CodeFail    = 500

	HeaderAccessToken = "XXL-JOB-ACCESS-TOKEN"
	// HeaderAppName is required by xxl-job-core 3.5.0 on every executor call.
	// The value must equal that executor's appname. 2.x executors ignore it.
	HeaderAppName   = "XXL-JOB-APPNAME"
	ContentTypeJSON = "application/json;charset=UTF-8"
)

// ErrTerminalCallback is returned when a callback would overwrite a log
// that already has a handle result. The stored row is left unchanged.
// The admin HTTP handler still answers code 200 so the executor stops retrying.
var ErrTerminalCallback = errors.New("log already finished")

// TerminalCallbackError is a batch that left at least one finished log unchanged.
// Applied are the items stored in that same batch. The handler counts those
// and still answers 200.
type TerminalCallbackError struct {
	Applied []HandleCallback
}

func (e *TerminalCallbackError) Error() string { return ErrTerminalCallback.Error() }

func (e *TerminalCallbackError) Unwrap() error { return ErrTerminalCallback }

// ReturnT is the common response envelope.
//
// 2.x puts the payload in content. xxl-job-core 3.x (com.xxl.tool.response.Response)
// puts it in data and still uses code 200/500. Msg is null on the 2.x success
// shape and "Success" on the 3.x success shape. Callers must accept either payload
// field. Success is code == 200.
type ReturnT struct {
	Code    int             `json:"code"`
	Msg     *string         `json:"msg"`
	Content json.RawMessage `json:"content"`
	Data    json.RawMessage `json:"data"`
}

// RegistryParam is POST /api/registry and /api/registryRemove.
type RegistryParam struct {
	RegistryGroup string `json:"registryGroup"`
	RegistryKey   string `json:"registryKey"`
	RegistryValue string `json:"registryValue"`
}

// HandleCallback is one callback item.
//
// 2.x posts a JSON array and spells the trigger time logDateTim.
// xxl-job-core 3.5.0 posts {"callbackList":[...]} and spells it logDateTime.
// Both fields are accepted. Zero values are omitted on marshal so a 2.x body
// does not grow a logDateTime key.
type HandleCallback struct {
	LogID       int64  `json:"logId"`
	LogDateTim  int64  `json:"logDateTim,omitempty"`
	LogDateTime int64  `json:"logDateTime,omitempty"`
	HandleCode  int    `json:"handleCode"`
	HandleMsg   string `json:"handleMsg"`
}

// TriggerParam is the body of POST {executor}/run (xxl-job-core 2.x) or
// POST {executor}/trigger (xxl-job-core 3.5.0). Field names match TriggerRequest.
type TriggerParam struct {
	JobID                 int64  `json:"jobId"`
	ExecutorHandler       string `json:"executorHandler"`
	ExecutorParams        string `json:"executorParams"`
	ExecutorBlockStrategy string `json:"executorBlockStrategy"`
	ExecutorTimeout       int    `json:"executorTimeout"`
	LogID                 int64  `json:"logId"`
	LogDateTime           int64  `json:"logDateTime"`
	GlueType              string `json:"glueType"`
	GlueSource            string `json:"glueSource"`
	GlueUpdatetime        int64  `json:"glueUpdatetime"`
	BroadcastIndex        int    `json:"broadcastIndex"`
	BroadcastTotal        int    `json:"broadcastTotal"`
}

// IdleBeatParam is POST /idleBeat. BUSYOVER sends the job being routed.
// The executor answers for that job id, not for instance-wide load.
type IdleBeatParam struct {
	JobID int64 `json:"jobId"`
}

// KillParam is POST /kill.
type KillParam struct {
	JobID int64 `json:"jobId"`
}

// LogParam is POST /log. The trigger time is logDateTim on 2.x and logDateTime
// on 3.5.0. The client sends both spellings of the same millisecond value so
// the executor opens the yyyy-MM-dd log file it wrote at trigger time.
type LogParam struct {
	LogDateTim  int64 `json:"logDateTim,omitempty"`
	LogDateTime int64 `json:"logDateTime,omitempty"`
	LogID       int64 `json:"logId"`
	FromLineNum int   `json:"fromLineNum"`
}

// LogResult is the /log payload. 2.x nests it under content. 3.5.0 nests it under data.
type LogResult struct {
	FromLineNum int    `json:"fromLineNum"`
	ToLineNum   int    `json:"toLineNum"`
	LogContent  string `json:"logContent"`
	IsEnd       bool   `json:"isEnd"`
}

// payload returns the 3.x data object when it is present, otherwise the 2.x content object.
func (e ReturnT) payload() json.RawMessage {
	if len(e.Data) > 0 && string(e.Data) != "null" {
		return e.Data
	}
	if len(e.Content) > 0 && string(e.Content) != "null" {
		return e.Content
	}
	return nil
}

// withBothDates copies a single trigger time into both historical spellings.
func (p LogParam) withBothDates() LogParam {
	if p.LogDateTime == 0 {
		p.LogDateTime = p.LogDateTim
	}
	if p.LogDateTim == 0 {
		p.LogDateTim = p.LogDateTime
	}
	return p
}
