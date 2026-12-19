package humacli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/danielgtaylor/huma/v2/humacli"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ExampleCLI() {
	// First, define your input options.
	type Options struct {
		Debug bool   `doc:"Enable debug logging"`
		Host  string `doc:"Hostname to listen on."`
		Port  int    `doc:"Port to listen on." short:"p" default:"8888"`
	}

	// Then, create the CLI.
	cli := humacli.New(func(hooks humacli.Hooks, opts *Options) {
		fmt.Printf("Options are debug:%v host:%v port%v\n",
			opts.Debug, opts.Host, opts.Port)

		// Set up the router & API
		mux := http.NewServeMux()
		api := humago.New(mux, huma.DefaultConfig("My API", "1.0.0"))

		huma.Register(api, huma.Operation{
			OperationID: "hello",
			Method:      http.MethodGet,
			Path:        "/hello",
		}, func(ctx context.Context, input *struct{}) (*struct{}, error) {
			// TODO: implement handler
			return nil, nil
		})

		srv := &http.Server{
			Addr:    fmt.Sprintf("%s:%d", opts.Host, opts.Port),
			Handler: mux,
			// TODO: Set up timeouts!
		}

		hooks.OnStart(func() {
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("listen: %s\n", err)
			}
		})

		hooks.OnStop(func() {
			srv.Shutdown(context.Background())
		})
	})

	// Run the thing!
	cli.Run()
}

func TestCLIPlain(t *testing.T) {
	type Options struct {
		Debug bool
		Host  string
		Port  int

		// ignore private fields, should not crash.
		ignore bool
	}

	cli := humacli.New(func(hooks humacli.Hooks, options *Options) {
		assert.True(t, options.Debug)
		assert.Equal(t, "localhost", options.Host)
		assert.Equal(t, 8001, options.Port)
		assert.False(t, options.ignore)
		hooks.OnStart(func() {
			// Do nothing
		})
	})

	cli.Root().SetArgs([]string{"--debug", "--host", "localhost", "--port", "8001"})
	cli.Run()
}

func TestCLIEnv(t *testing.T) {
	type Options struct {
		Debug bool
		Host  string
		Port  int
	}

	t.Setenv("SERVICE_DEBUG", "true")
	t.Setenv("SERVICE_HOST", "localhost")
	t.Setenv("SERVICE_PORT", "8001")

	cli := humacli.New(func(hooks humacli.Hooks, options *Options) {
		assert.True(t, options.Debug)
		assert.Equal(t, "localhost", options.Host)
		assert.Equal(t, 8001, options.Port)
		hooks.OnStart(func() {
			// Do nothing
		})
	})

	cli.Root().SetArgs([]string{})
	cli.Run()
}

func TestCLIAdvanced(t *testing.T) {
	type DebugOption struct {
		Debug bool `doc:"Enable debug mode." default:"false"`
	}

	type Options struct {
		// Example of option composition via embedded type.
		DebugOption
		Host    string        `doc:"Hostname to listen on."`
		Port    *int          `doc:"Port to listen on." short:"p" default:"8000"`
		Timeout time.Duration `doc:"Request timeout." default:"5s"`
	}

	cli := humacli.New(func(hooks humacli.Hooks, options *Options) {
		assert.True(t, options.Debug)
		assert.Equal(t, "localhost", options.Host)
		assert.Equal(t, 8001, *options.Port)
		assert.Equal(t, 10*time.Second, options.Timeout)
		hooks.OnStart(func() {
			// Do nothing
		})
	})

	// A custom pre-run isn't overwritten and should still work!
	customPreRun := false
	cli.Root().PersistentPreRun = func(cmd *cobra.Command, args []string) {
		customPreRun = true
	}

	cli.Root().SetArgs([]string{"--debug", "--host", "localhost", "--port", "8001", "--timeout", "10s"})
	cli.Run()
	assert.True(t, customPreRun)
}

func TestCLIHelp(t *testing.T) {
	type Options struct {
		Debug bool
		Host  string
		Port  int
	}

	cli := humacli.New(func(hooks humacli.Hooks, options *Options) {
		// Do nothing
	})

	cli.Root().Use = "myapp"
	cli.Root().SetArgs([]string{"--help"})
	buf := bytes.NewBuffer(nil)
	cli.Root().SetOut(buf)
	cli.Root().SetErr(buf)
	cli.Run()

	assert.Equal(t, "Usage:\n  myapp [flags]\n\nFlags:\n      --debug[=true|false]   \n  -h, --help[=true|false]    help for myapp\n      --host string          \n      --port int\n", buf.String())
}

func TestCLICommandWithOptions(t *testing.T) {
	type Options struct {
		Debug bool
	}

	cli := humacli.New(func(hooks humacli.Hooks, options *Options) {
		// Do nothing
	})

	wasSet := false
	cli.Root().AddCommand(&cobra.Command{
		Use: "custom",
		Run: humacli.WithOptions(func(cmd *cobra.Command, args []string, options *Options) {
			if options.Debug {
				wasSet = true
			}
		}),
	})

	cli.Root().SetArgs([]string{"custom", "--debug"})
	cli.Run()

	assert.True(t, wasSet)
}

func TestCLIShutdown(t *testing.T) {
	type Options struct{}

	started := make(chan bool, 1)
	stopping := make(chan bool, 1)
	cli := humacli.New(func(hooks humacli.Hooks, options *Options) {
		hooks.OnStart(func() {
			started <- true
			<-stopping
		})
		hooks.OnStop(func() {
			stopping <- true
		})
	})

	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatalf("failed to find process: %v", os.Getpid())
	}

	go func() {
		time.Sleep(10 * time.Millisecond)
		p.Signal(os.Interrupt)
	}()

	cli.Root().SetArgs([]string{})
	cli.Run()
	assert.True(t, <-started)
}

func captureSlog(t *testing.T) *bytes.Buffer {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestCLIShutdownLogsWithSlog(t *testing.T) {
	type Options struct{}

	buf := captureSlog(t)

	started := make(chan bool, 1)
	stopping := make(chan bool, 1)
	cli := humacli.New(func(hooks humacli.Hooks, options *Options) {
		hooks.OnStart(func() {
			started <- true
			<-stopping
		})
		hooks.OnStop(func() {
			stopping <- true
		})
	})

	p, err := os.FindProcess(os.Getpid())
	require.NoError(t, err)

	go func() {
		<-started
		p.Signal(os.Interrupt)
	}()

	cli.Root().SetArgs([]string{})
	cli.Run()

	var rec map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &rec), "expected a single structured log record, got %q", buf.String())
	assert.Equal(t, "INFO", rec["level"])
	assert.Equal(t, "Gracefully shutting down the server...", rec["msg"])
}

func TestCLIUnexportedFieldWarnsWithSlog(t *testing.T) {
	type Options struct {
		Debug  bool
		hidden string //nolint:unused
	}

	buf := captureSlog(t)

	humacli.New(func(hooks humacli.Hooks, options *Options) {})

	var rec map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &rec), "expected a single structured log record, got %q", buf.String())
	assert.Equal(t, "WARN", rec["level"])
	assert.Equal(t, "hidden", rec["field"])
}

func TestCLIBadType(t *testing.T) {
	type Options struct {
		Debug []struct{}
	}

	assert.Panics(t, func() {
		humacli.New(func(hooks humacli.Hooks, options *Options) {})
	})
}

func TestCLIBadDefaults(t *testing.T) {
	type OptionsBool struct {
		Debug bool `default:"notabool"`
	}

	type OptionsInt struct {
		Debug int `default:"notanint"`
	}

	assert.Panics(t, func() {
		humacli.New(func(hooks humacli.Hooks, options *OptionsBool) {})
	})

	assert.Panics(t, func() {
		humacli.New(func(hooks humacli.Hooks, options *OptionsInt) {})
	})
}

func TestCLINestedOptions(t *testing.T) {
	type OptionsA struct {
		One int `name:"one"`
	}

	type OptionsB struct {
		Two     int       `name:"two"`
		APtr    *OptionsA `name:"a-ptr"`
		ADirect OptionsA  `name:"a-direct"`
	}

	t.Run("cli", func(t *testing.T) {
		cli := humacli.New(func(hooks humacli.Hooks, options *OptionsB) {
			assert.Equal(t, 1, options.APtr.One)
			assert.Equal(t, 2, options.ADirect.One)
			assert.Equal(t, 3, options.Two)
			hooks.OnStart(func() {})
		})

		cli.Root().SetArgs([]string{
			"--a-ptr.one", "1",
			"--a-direct.one", "2",
			"--two", "3",
		})
		cli.Run()
	})

	t.Run("env", func(t *testing.T) {
		cli := humacli.New(func(hooks humacli.Hooks, options *OptionsB) {
			assert.Equal(t, 4, options.APtr.One)
			assert.Equal(t, 5, options.ADirect.One)
			assert.Equal(t, 6, options.Two)
			hooks.OnStart(func() {})
		})

		t.Setenv("SERVICE_A_PTR_ONE", "4")
		t.Setenv("SERVICE_A_DIRECT_ONE", "5")
		t.Setenv("SERVICE_TWO", "6")

		cli.Root().SetArgs([]string{})
		cli.Run()
	})
}

func TestCLIPriority(t *testing.T) {
	type Options struct {
		WithEnv  int `name:"with-env"`
		WithFlag int `name:"with-flag"`
		WithBoth int `name:"with-both"`
	}

	cli := humacli.New(func(hooks humacli.Hooks, options *Options) {
		assert.Equal(t, 1, options.WithEnv)
		assert.Equal(t, 20, options.WithFlag)
		assert.Equal(t, 30, options.WithBoth)
		hooks.OnStart(func() {})
	})

	t.Setenv("SERVICE_WITH_ENV", "1")
	t.Setenv("SERVICE_WITH_BOTH", "3")

	cli.Root().SetArgs([]string{
		"--with-flag", "20",
		"--with-both", "30",
	})
	cli.Run()
}
