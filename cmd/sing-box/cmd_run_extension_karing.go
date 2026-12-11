//karing

package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"
	"github.com/sagernet/sing-box/experimental/libbox"
	"github.com/sagernet/sing-box/log"
	E "github.com/sagernet/sing/common/exceptions"

	"github.com/spf13/cobra"
)

var commandRun2 = &cobra.Command{
	Use:   "run2",
	Short: "Run service",
	Run: func(cmd *cobra.Command, args []string) {
		err := runService()
		if err != nil {
			log.Fatal(err)
		}
	},
}
var httpServer *http.Server
var boxService *libbox.BoxService
var quit = make(chan struct{})
var invokingError error

func init() {
	mainCommand.AddCommand(commandRun2)
}

func createHttpServer() error {
	if serviceHttpPort != 0 {
		r := chi.NewMux()
		r.Route("/reload", func(r chi.Router) {
			r.Get("/", func(w http.ResponseWriter, r *http.Request) {

				extra, err := restartService()
				if err == nil {
					render.JSON(w, r, render.M{
						"err":   nil,
						"extra": nil,
					})
					return
				}
				render.JSON(w, r, render.M{
					"err":   err.Error(),
					"extra": extra,
				})

				go func() {
					time.Sleep(1 * time.Second)
					quit <- struct{}{}
				}()
			})
		})
		r.Route("/stop", func(r chi.Router) {
			r.Get("/", func(w http.ResponseWriter, r *http.Request) {
				quit <- struct{}{}
				render.JSON(w, r, render.M{
					"err": nil,
				})
			})
		})
		r.Route("/clashiApiConnections", func(r chi.Router) {
			r.Get("/", func(w http.ResponseWriter, r *http.Request) {
				if boxService == nil {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					w.Write([]byte(`{"err": "service not running"}`))
					return
				}
				includeConnections := r.URL.Query().Get("includeConnections") == "true"
				content := boxService.GetConnections(includeConnections)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(content))
			})
		})
		httpServer = &http.Server{
			Addr:    fmt.Sprintf("127.0.0.1:%d", serviceHttpPort),
			Handler: r,
		}
		go func() {
			err := httpServer.ListenAndServe()
			if err != nil && !errors.Is(err, http.ErrServerClosed) && !E.IsClosed(err) && boxService != nil {
				log.Fatal(E.Cause(err, "serve HTTP server"))
			}
		}()
	}

	if connectedPort != 0 {
		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", connectedPort))
		if err != nil {
			return err
		} else {
			conn.Close()
		}
	}
	return nil
}

func destoryServer() {
	server := httpServer
	httpServer = nil
	if server != nil {
		server.Close()
	}
}

func restartService() (map[string]string, error) {
	if invokingError != nil {
		return nil, invokingError
	}
	invokingError = errors.New("service is restarting, please retry later")
	defer func() {
		invokingError = nil
	}()
	if boxService == nil {
		return nil, errors.New("service is not running")
	}
	var err error
	var closeErr bool
	var configContent []byte
	for _, path := range configPaths {
		configContent, err = os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if len(configContent) == 0 {
			return nil, E.New("file content is empty: ", path)
		}
		break
	}
	closeErr, err = boxService.Reload(string(configContent))
	if err != nil {
		if closeErr {
			var extra = make(map[string]string)
			extra["is_close_error"] = "true"
			return extra, err
		}
		return nil, err
	}
	libbox.StderrCheckAndCapture()
	return nil, nil
}

func destroyService() error {
	service := boxService
	boxService = nil
	if service != nil {
		return service.Close()
	}
	return nil
}

func createService() (err error) {
	defer func() {
		if e := recover(); e != nil {
			panicErrMessage := fmt.Sprintf("%v", e)
			stack := libbox.SentryTrim(string(debug.Stack()))
			err = E.New(panicErrMessage, "\n", "panic: create createService", "\n", stack)
			libbox.SentryCapturePanicMessage(panicErrMessage, "panic: createService", stack)
		}
	}()

	if len(configPaths) == 0 {
		return E.New("param [config] not found")
	}
	var configContent []byte
	for _, path := range configPaths {
		configContent, err = os.ReadFile(path)
		if err != nil {
			return err
		}
		if len(configContent) == 0 {
			return E.New("file content is empty: ", path)
		}
		break
	}

	boxService, err = libbox.NewService(nil, nil) // &platformInterfaceWrapperImpl{}
	if err != nil {
		return err
	}

	err = boxService.Start(string(configContent))
	if err != nil {
		return err
	}

	return nil
}

func runService() (err error) {
	err = createService()
	if err != nil {
		return err
	}
	err = createHttpServer()
	if err != nil {
		return err
	}

	<-quit
	destroyAll()
	terminateCurrentProcess()
	return nil
}

func destroyAll() {
	defer func() {
		if e := recover(); e != nil {
			errMessage := fmt.Sprintf("%v", e)
			log.Error("panic: ", errMessage)
		}
		terminateCurrentProcess()
	}()
	destoryServer()
	destroyService()
}

type platformInterfaceWrapperImpl struct {
}

func (w *platformInterfaceWrapperImpl) LocalDNSTransport() libbox.LocalDNSTransport {
	return nil
}

func (w *platformInterfaceWrapperImpl) UsePlatformAutoDetectInterfaceControl() bool {
	return false
}

func (w *platformInterfaceWrapperImpl) AutoDetectInterfaceControl(fd int32) error {
	return nil
}

func (w *platformInterfaceWrapperImpl) OpenTun(options libbox.TunOptions) (int32, error) {
	return 0, nil
}

func (w *platformInterfaceWrapperImpl) CloseTun(fd int32) error {
	return nil
}

func (w *platformInterfaceWrapperImpl) UseProcFS() bool {
	return false
}

func (w *platformInterfaceWrapperImpl) FindConnectionOwner(ipProtocol int32, sourceAddress string, sourcePort int32, destinationAddress string, destinationPort int32) (*libbox.ConnectionOwner, error) {
	return nil, nil
}

func (w *platformInterfaceWrapperImpl) StartDefaultInterfaceMonitor(listener libbox.InterfaceUpdateListener) error {
	return nil
}

func (w *platformInterfaceWrapperImpl) CloseDefaultInterfaceMonitor(listener libbox.InterfaceUpdateListener) error {
	return nil
}

func (w *platformInterfaceWrapperImpl) GetInterfaces() (libbox.NetworkInterfaceIterator, error) {
	return nil, nil
}

func (w *platformInterfaceWrapperImpl) UnderNetworkExtension() bool {
	return false
}

func (p *platformInterfaceWrapperImpl) UnderAppStore() bool {
	return false
}

func (w *platformInterfaceWrapperImpl) IncludeAllNetworks() bool {
	return false
}

func (w *platformInterfaceWrapperImpl) ReadWIFIState() *libbox.WIFIState {
	return nil
}

func (w *platformInterfaceWrapperImpl) SystemCertificates() libbox.StringIterator {
	return nil
}

func (w *platformInterfaceWrapperImpl) ClearDNSCache() {}

func (w *platformInterfaceWrapperImpl) SendNotification(notification *libbox.Notification) error {
	return nil
}

func (w *platformInterfaceWrapperImpl) GetAssetContent(path string) ([]byte, error) {
	return nil, nil
}
