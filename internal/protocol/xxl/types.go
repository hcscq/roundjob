// Package xxl speaks the public XXL-JOB HTTP contract.
//
// Field names follow the 2.x executor protocol, including the historical
// callback/log typo logDateTim. Trigger requests use logDateTime (with the e).
// This package does not vendor xxl-job-core.
package xxl

import "encoding/json"

const (
	CodeSuccess = 200
	CodeFail    = 500

	HeaderAccessToken = "XXL-JOB-ACCESS-TOKEN"
	ContentTypeJSON   = "application/json;charset=UTF-8"
)

// ReturnT is the common response envelope. Msg and Content are null on success.
type ReturnT struct {
	Code    int             `json:"code"`
	Msg     *string         `json:"msg"`
	Content json.RawMessage `json:"content"`
}

// RegistryParam is POST /api/registry and /api/registryRemove.
type RegistryParam struct {
	RegistryGroup string `json:"registryGroup"`
	RegistryKey   string `json:"registryKey"`
	RegistryValue string `json:"registryValue"`
}

// HandleCallback is one element of POST /api/callback.
// LogDateTim keeps the official spelling.
type HandleCallback struct {
	LogID      int64  `json:"logId"`
	LogDateTim int64  `json:"logDateTim"`
	HandleCode int    `json:"handleCode"`
	HandleMsg  string `json:"handleMsg"`
}

// TriggerParam is the body of POST {executor}/run (or the configured trigger path).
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

// IdleBeatParam is POST /idleBeat. It identifies one job, not the instance load.
type IdleBeatParam struct {
	JobID int64 `json:"jobId"`
}

// KillParam is POST /kill.
type KillParam struct {
	JobID int64 `json:"jobId"`
}

// LogParam is POST /log. LogDateTim is the trigger time in milliseconds.
type LogParam struct {
	LogDateTim  int64 `json:"logDateTim"`
	LogID       int64 `json:"logId"`
	FromLineNum int   `json:"fromLineNum"`
}

// LogResult is ReturnT.content for /log.
type LogResult struct {
	FromLineNum int    `json:"fromLineNum"`
	ToLineNum   int    `json:"toLineNum"`
	LogContent  string `json:"logContent"`
	IsEnd       bool   `json:"isEnd"`
}
