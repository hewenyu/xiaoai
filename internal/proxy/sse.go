package proxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
)

const (
	sseFieldEvent = "event"
	sseFieldData  = "data"
	sseDone       = "[DONE]"
)

type frameReader struct {
	br         *bufio.Reader
	midLine    bool
	hasContent bool
}

func newFrameReader(src io.Reader) *frameReader {
	return &frameReader{br: bufio.NewReaderSize(src, streamReadBufferBytes)}
}

func (f *frameReader) next(limit int) (frame []byte, complete bool, err error) {
	for {
		chunk, readErr := f.br.ReadSlice('\n')
		frame = append(frame, chunk...)
		switch readErr {
		case nil:
			blank := !f.midLine && isBlankLine(chunk)
			f.midLine = false
			if blank && f.hasContent {
				f.hasContent = false
				return frame, true, nil
			}
			f.hasContent = f.hasContent || !blank
		case bufio.ErrBufferFull:
			f.midLine, f.hasContent = true, true
		default:
			return frame, false, readErr
		}
		if len(frame) > limit {
			return frame, false, nil
		}
	}
}

func isBlankLine(line []byte) bool {
	return string(line) == "\n" || string(line) == "\r\n"
}

type splitFrame struct {
	open      bool
	abandoned bool
	buf       []byte
}

func (s *splitFrame) add(chunk []byte, complete bool) (frame []byte, whole bool) {
	if !s.abandoned && len(s.buf)+len(chunk) > maxUpstreamBodyBytes {
		s.abandoned, s.buf = true, nil
	}
	if !s.abandoned {
		s.buf = append(s.buf, chunk...)
	}
	if !complete {
		s.open = true
		return nil, false
	}
	frame, whole = s.buf, !s.abandoned
	*s = splitFrame{}
	return frame, whole
}

type eventProbe struct {
	Type    string          `json:"type"`
	Status  string          `json:"status"`
	Error   json.RawMessage `json:"error"`
	Usage   json.RawMessage `json:"usage"`
	Message *struct {
		Usage json.RawMessage `json:"usage"`
	} `json:"message"`
	Response *struct {
		Status string          `json:"status"`
		Error  json.RawMessage `json:"error"`
		Usage  json.RawMessage `json:"usage"`
	} `json:"response"`
}

func (p eventProbe) reportsFailure() bool {
	if p.Type == eventError || !absentJSON(p.Error) {
		return true
	}
	return p.Response != nil && (p.Response.Status == statusFailed || !absentJSON(p.Response.Error))
}

type frameInfo struct {
	event     string
	data      []byte
	hasField  bool
	malformed bool
	probe     eventProbe
}

func decodeFrame(frame []byte) frameInfo {
	var info frameInfo
	dataLines := 0
	for len(frame) > 0 {
		line, rest, _ := bytes.Cut(frame, []byte{'\n'})
		frame = rest
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		name, value, _ := bytes.Cut(line, []byte{':'})
		value = bytes.TrimPrefix(value, []byte{' '})
		switch string(name) {
		case sseFieldEvent:
			info.event = string(value)
		case sseFieldData:
			if dataLines == 0 {
				info.data = slices.Clip(value)
			} else {
				info.data = append(append(info.data, '\n'), value...)
			}
			dataLines++
		}
		info.hasField = true
	}
	if len(info.data) > 0 {
		err := json.Unmarshal(info.data, &info.probe)
		var mistyped *json.UnmarshalTypeError
		info.malformed = err != nil && !errors.As(err, &mistyped) && !info.done()
	}
	if info.event == "" {
		info.event = info.probe.Type
	}
	return info
}

func (info frameInfo) done() bool {
	return string(bytes.TrimSpace(info.data)) == sseDone
}

func (info frameInfo) droppable() bool {
	return !info.hasField || info.event == eventPing
}

func (info frameInfo) role(w wire, sawMessageStart *bool) frameRole {
	switch {
	case info.droppable():
		return roleDrop
	case info.event == eventError, info.event == eventResponseFailed, info.probe.reportsFailure(), info.done():
		return roleFailure
	}
	return w.frameRole(info.event, sawMessageStart)
}

type usageCounts struct {
	InputTokens  *float64 `json:"input_tokens"`
	OutputTokens *float64 `json:"output_tokens"`
}

type streamStats struct {
	dataBytes    int
	inputTokens  int
	outputTokens int
	hasOutput    bool
	terminated   bool
}

func (s *streamStats) observe(w wire, info frameInfo) {
	if info.malformed {
		return
	}
	s.dataBytes += len(info.data)
	s.absorb(info.probe.Usage)
	if info.probe.Message != nil {
		s.absorbInput(info.probe.Message.Usage)
	}
	if info.probe.Response != nil {
		s.absorb(info.probe.Response.Usage)
	}
	if w.terminalEvent(info.event) {
		s.terminated = true
	}
}

func (s *streamStats) absorb(raw json.RawMessage) {
	if usage := s.absorbInput(raw); usage.OutputTokens != nil && *usage.OutputTokens >= 0 {
		s.outputTokens, s.hasOutput = int(*usage.OutputTokens), true
	}
}

func (s *streamStats) absorbInput(raw json.RawMessage) usageCounts {
	var usage usageCounts
	if len(raw) == 0 || json.Unmarshal(raw, &usage) != nil {
		return usageCounts{}
	}
	if usage.InputTokens != nil && *usage.InputTokens >= 0 {
		s.inputTokens = int(*usage.InputTokens)
	}
	return usage
}

func (s *streamStats) generatedTokens() int {
	if s.hasOutput {
		return s.outputTokens
	}
	return s.dataBytes / estimatedBytesPerOutputToken
}
