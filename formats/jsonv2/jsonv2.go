//go:build go1.27 && goexperiment.jsonv2

package jsonv2

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"sync"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/internal/jsonv2flag"
)

var (
	marshalOpts = json.JoinOptions(
		json.Deterministic(true),           // sort map keys, as encoding/json does
		jsontext.AllowInvalidUTF8(true),    // error bodies echo raw request input
		jsontext.AllowDuplicateNames(true), // no name check on output, as with encoding/json
		jsonv1.FormatDurationAsNano(true),  // the schema says integer
	)
	unmarshalOpts = jsonv1.FormatDurationAsNano(true)

	buffers = sync.Pool{New: func() any { return new(bytes.Buffer) }}
)

var format = huma.Format{
	// Marshal buffers the value, so that it writes nothing if marshaling fails.
	Marshal: func(w io.Writer, v any) error {
		buf := buffers.Get().(*bytes.Buffer)
		defer func() {
			// Same limit as the request body pool in huma.go. A lower limit
			// drops the buffer, and grows a new one, for each large response.
			if buf.Cap() <= 1<<20 {
				buf.Reset()
				buffers.Put(buf)
			}
		}()
		if err := json.MarshalWrite(buf, v, marshalOpts); err != nil {
			return err
		}
		buf.WriteByte('\n')
		_, err := w.Write(buf.Bytes())
		return err
	},
	Unmarshal: func(data []byte, v any) error {
		return json.Unmarshal(data, v, unmarshalOpts)
	},
}

func init() {
	huma.DefaultJSONFormat = format
	huma.DefaultFormats["application/json"] = format
	huma.DefaultFormats["json"] = format
	huma.ValidateStrictCasing = true
	jsonv2flag.Imported = true
}
