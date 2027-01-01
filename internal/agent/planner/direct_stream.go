package planner

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/snowtraces/youyou/internal/model"
	"github.com/snowtraces/youyou/internal/task"
)

type extractorState int

const (
	extScan extractorState = iota
	extInString
	extAfterDirectKey
	extWaitDirectQuote
	extInDirectValue
	extDone
)

// directResponseStreamExtractor incrementally extracts the top-level
// "direct_response" string field from a streaming JSON planning response,
// decoding JSON escapes on the fly so callers can emit live plain-text deltas
// without waiting for the full JSON object to close.
type directResponseStreamExtractor struct {
	state      extractorState
	depth      int
	inEscape   bool
	keyBuf     strings.Builder
	keyTrack   bool
	unicodeBuf strings.Builder
	inUnicode  bool
	hasHighSur bool
	highSur    rune
	pendingUTF string
	emitted    bool
}

func newDirectResponseStreamExtractor() *directResponseStreamExtractor {
	return &directResponseStreamExtractor{state: extScan}
}

func (e *directResponseStreamExtractor) Emitted() bool { return e.emitted }

func (e *directResponseStreamExtractor) Feed(chunk string) string {
	if e.state == extDone || (chunk == "" && e.pendingUTF == "") {
		return ""
	}
	data := e.pendingUTF + chunk
	e.pendingUTF = ""
	var out strings.Builder
	for i := 0; i < len(data); {
		if !utf8.FullRuneInString(data[i:]) {
			e.pendingUTF = data[i:]
			break
		}
		r, size := utf8.DecodeRuneInString(data[i:])
		i += size
		switch e.state {
		case extDone:
			return out.String()
		case extScan:
			switch r {
			case '{', '[':
				e.depth++
			case '}', ']':
				if e.depth > 0 {
					e.depth--
				}
			case '"':
				e.state = extInString
				e.inEscape = false
				e.keyTrack = e.depth == 1
				e.keyBuf.Reset()
			}
		case extInString:
			if e.inEscape {
				e.inEscape = false
				if e.keyTrack {
					e.keyBuf.WriteRune(r)
				}
				continue
			}
			if r == '\\' {
				e.inEscape = true
				continue
			}
			if r == '"' {
				if e.keyTrack && e.keyBuf.String() == "direct_response" {
					e.state = extAfterDirectKey
				} else {
					e.state = extScan
				}
				e.keyTrack = false
				e.keyBuf.Reset()
				continue
			}
			if e.keyTrack {
				if e.keyBuf.Len() < 32 {
					e.keyBuf.WriteRune(r)
				} else {
					e.keyTrack = false
				}
			}
		case extAfterDirectKey:
			switch r {
			case ' ', '\t', '\r', '\n':
			case ':':
				e.state = extWaitDirectQuote
			default:
				e.state = extScan
			}
		case extWaitDirectQuote:
			switch r {
			case ' ', '\t', '\r', '\n':
			case '"':
				e.state = extInDirectValue
				e.inEscape = false
				e.inUnicode = false
				e.unicodeBuf.Reset()
			default:
				// e.g. null or unexpected non-string value
				e.state = extScan
			}
		case extInDirectValue:
			e.feedValueRune(r, &out)
		}
	}
	if out.Len() > 0 {
		e.emitted = true
	}
	return out.String()
}

func (e *directResponseStreamExtractor) feedValueRune(r rune, out *strings.Builder) {
	if e.inUnicode {
		e.unicodeBuf.WriteRune(r)
		if e.unicodeBuf.Len() < 4 {
			return
		}
		hexStr := e.unicodeBuf.String()
		e.unicodeBuf.Reset()
		e.inUnicode = false
		code, err := strconv.ParseUint(hexStr, 16, 16)
		if err != nil {
			return
		}
		decoded := rune(code)
		if e.hasHighSur {
			e.hasHighSur = false
			if decoded >= 0xDC00 && decoded <= 0xDFFF {
				out.WriteRune(utf16.DecodeRune(e.highSur, decoded))
				return
			}
			out.WriteRune(utf8.RuneError)
		}
		if decoded >= 0xD800 && decoded <= 0xDBFF {
			e.highSur = decoded
			e.hasHighSur = true
			return
		}
		out.WriteRune(decoded)
		return
	}
	if e.inEscape {
		e.inEscape = false
		switch r {
		case '"', '\\', '/':
			out.WriteRune(r)
		case 'n':
			out.WriteByte('\n')
		case 'r':
			out.WriteByte('\r')
		case 't':
			out.WriteByte('\t')
		case 'b':
			out.WriteByte('\b')
		case 'f':
			out.WriteByte('\f')
		case 'u':
			e.inUnicode = true
			e.unicodeBuf.Reset()
		default:
			out.WriteRune(r)
		}
		return
	}
	if r == '\\' {
		e.inEscape = true
		return
	}
	if r == '"' {
		e.state = extDone
		return
	}
	out.WriteRune(r)
}

// streamPlanResponse streams a planning completion and opportunistically
// emits the decoded top-level direct_response field as live deltas. It returns
// usedStream=false if streaming fails before producing any content so the
// caller can fall back to provider.Chat.
func streamPlanResponse(ctx context.Context, provider model.Provider, req model.ChatRequest) (response *model.ChatResponse, emittedDirect bool, usedStream bool, err error) {
	chunks, err := provider.Stream(ctx, req)
	if err != nil {
		return nil, false, false, err
	}
	var raw strings.Builder
	extractor := newDirectResponseStreamExtractor()
	resp := &model.ChatResponse{}
	for chunk := range chunks {
		if chunk.Error != nil {
			if raw.Len() == 0 {
				return nil, false, false, chunk.Error
			}
			return nil, extractor.Emitted(), true, chunk.Error
		}
		if chunk.ID != "" {
			resp.ID = chunk.ID
		}
		if chunk.Model != "" {
			resp.Model = chunk.Model
		}
		if chunk.FinishReason != "" {
			resp.FinishReason = chunk.FinishReason
		}
		if chunk.Usage != nil {
			resp.Usage = chunk.Usage
		}
		if chunk.Delta != "" {
			raw.WriteString(chunk.Delta)
			if text := extractor.Feed(chunk.Delta); text != "" {
				task.ReportStreamDelta(ctx, text)
			}
		}
	}
	resp.Content = raw.String()
	return resp, extractor.Emitted(), true, nil
}
