package huma_test

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"os"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"
)

type closeUploadForm struct {
	Title string        `form:"title" minLength:"3"`
	File  huma.FormFile `form:"file" contentType:"application/octet-stream"`
}

type closeUploadInput struct {
	Fail    bool `query:"fail"`
	RawBody huma.MultipartFormFiles[closeUploadForm]
}

var closeUploadOpened *os.File

func (in *closeUploadInput) Resolve(ctx huma.Context) []error {
	if d := in.RawBody.Data(); d != nil && d.File.IsSet {
		closeUploadOpened, _ = d.File.File.(*os.File)
	}
	if in.Fail {
		return []error{errors.New("rejected by resolver")}
	}
	return nil
}

func TestMultipartFormFilesClosedWhenHandlerSkipped(t *testing.T) {
	_, api := humatest.New(t)
	huma.Post(api, "/upload", func(ctx context.Context, in *closeUploadInput) (*struct{}, error) {
		in.RawBody.Data().File.Close()
		return nil, nil
	})

	for _, tc := range []struct{ name, path, title string }{
		{"handler runs", "/upload", "valid title"},
		{"field validation error", "/upload", "x"},
		{"resolver error", "/upload?fail=true", "valid title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			w := multipart.NewWriter(&body)
			w.WriteField("title", tc.title)
			fw, _ := w.CreateFormFile("file", "big.bin")
			fw.Write(make([]byte, 64<<10))
			w.Close()

			resp := api.Post(tc.path, "Content-Type: "+w.FormDataContentType(), &body)

			if closeUploadOpened == nil {
				t.Fatal("no disk-backed file was opened")
			}
			if err := closeUploadOpened.Close(); err == nil {
				t.Errorf("status %d: file was still open after the request", resp.Code)
			}
			closeUploadOpened = nil
		})
	}
}
