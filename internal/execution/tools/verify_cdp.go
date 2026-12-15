package tools

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PizenLabs/ohgo/internal/execution/sandbox"
)

// DevTools protocol bounds. The geometry payload is a handful of rects, so a
// generous cap still refuses a runaway page without truncating a real answer.
const (
	cdpMaxMessageBytes = 16 << 20
	cdpWebSocketGUID   = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

// headlessBrowser owns one launched Chromium process and the goroutine
// reaping it. The geometry probe uses it for one shot; the live browser
// provider holds it for a session. One launcher, two lifetimes.
type headlessBrowser struct {
	cmd     *exec.Cmd
	exited  chan struct{}
	stderr  *boundedOutput
	waitMu  sync.Mutex
	waitErr error
}

// startHeadlessBrowser launches an isolated headless Chromium against a fresh
// profile in dir, listening on an ephemeral DevTools port. It is the
// measurement path: verify never shows a window.
func startHeadlessBrowser(ctx context.Context, binary, dir string) (*headlessBrowser, error) {
	return startBrowser(ctx, binary, dir, true)
}

// startBrowser launches one isolated Chromium. headless=false creates a real
// window the human can inspect; the live provider uses that so the session is
// visible, while verify keeps the measurement path headless. The process,
// profile isolation, DevTools port, and lifecycle are identical either way.
func startBrowser(ctx context.Context, binary, dir string, headless bool) (*headlessBrowser, error) {
	args := []string{
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-background-networking",
		"--disk-cache-size=0",
		"--media-cache-size=0",
		"--hide-scrollbars",
		"--force-device-scale-factor=1",
		"--remote-debugging-port=0",
		"--remote-debugging-address=127.0.0.1",
		"--user-data-dir=" + dir,
		"about:blank",
	}
	if headless {
		args = append([]string{"--headless", "--disable-gpu"}, args...)
	}
	if os.Getenv("OHGO_BROWSER_NO_SANDBOX") == "1" {
		args = append([]string{"--no-sandbox"}, args...)
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	sandbox.Configure(cmd)
	stderr := newBoundedOutput(verifyEvidenceTailBytes * 2)
	cmd.Stdout = io.Discard
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	browser := &headlessBrowser{cmd: cmd, exited: make(chan struct{}), stderr: stderr}
	go func() {
		err := cmd.Wait()
		browser.waitMu.Lock()
		browser.waitErr = err
		browser.waitMu.Unlock()
		close(browser.exited)
	}()
	return browser, nil
}

// port waits for the DevTools port Chromium writes into its profile.
func (b *headlessBrowser) port(ctx context.Context, dir string) (int, error) {
	return waitDevToolsPort(ctx, dir, b.exited, &b.waitMu, &b.waitErr)
}

// kill terminates the process and waits for the reaper.
func (b *headlessBrowser) kill() {
	_ = sandbox.Kill(b.cmd)
	<-b.exited
}

// runHeadlessGeometry launches one isolated headless browser, emulates the
// requested viewport through the DevTools protocol, and returns the measured
// rects plus visible page text. Emulation is required because the headless CLI
// refuses window widths below 500 CSS pixels, which would make a mobile
// viewport check silently assert the wrong layout.
func runHeadlessGeometry(ctx context.Context, binary, rawURL string, viewport verifyViewport, selectors []string, motion *verifyMotionSpec, timeout time.Duration) (verifyGeometryProbeResult, error) {
	var empty verifyGeometryProbeResult
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dir, err := os.MkdirTemp("", "ohgo-geometry-")
	if err != nil {
		return empty, fmt.Errorf("%w: %v", errGeometryUnsupported, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	browser, err := startHeadlessBrowser(runCtx, binary, dir)
	if err != nil {
		return empty, fmt.Errorf("%w: %v", errGeometryUnsupported, err)
	}
	defer browser.kill()

	port, err := browser.port(runCtx, dir)
	if err != nil {
		return empty, fmt.Errorf("%w: %v: %s", errGeometryUnsupported, err, browser.stderr.Tail(verifyEvidenceTailBytes))
	}
	wsURL, err := newCDPTarget(runCtx, port)
	if err != nil {
		return empty, fmt.Errorf("%w: %v", errGeometryUnsupported, err)
	}
	client, err := dialCDP(runCtx, wsURL, timeout)
	if err != nil {
		return empty, fmt.Errorf("%w: %v", errGeometryUnsupported, err)
	}
	defer client.Close()

	if err := client.call("Page.enable", nil, nil); err != nil {
		return empty, fmt.Errorf("%w: %v", errGeometryUnsupported, err)
	}
	// Verification measures the default experience. Headless Chromium reports
	// prefers-reduced-motion: reduce, which collapses every animation with the
	// site's reduced-motion rule; a real run then edited product CSS so the
	// harness could see motion. Emulate no-preference before navigation so the
	// check observes what an ordinary visitor sees.
	_ = client.call("Emulation.setEmulatedMedia", map[string]any{
		"features": []any{map[string]any{
			"name":  "prefers-reduced-motion",
			"value": "no-preference",
		}},
	}, nil)
	if err := client.call("Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             viewport.Width,
		"height":            viewport.Height,
		"deviceScaleFactor": 1,
		"mobile":            false,
		"screenWidth":       viewport.Width,
		"screenHeight":      viewport.Height,
	}, nil); err != nil {
		return empty, fmt.Errorf("%w: %v", errGeometryUnsupported, err)
	}
	if err := client.call("Page.navigate", map[string]any{"url": rawURL}, nil); err != nil {
		return empty, err
	}
	if err := client.waitEvent("Page.loadEventFired"); err != nil {
		return empty, fmt.Errorf("waiting for page load: %w", err)
	}
	var evaluated cdpEvaluateResult
	if err := client.call("Runtime.evaluate", map[string]any{
		"expression":    geometryExpression(selectors, motion),
		"awaitPromise":  true,
		"returnByValue": true,
	}, &evaluated); err != nil {
		return empty, err
	}
	if evaluated.ExceptionDetails != nil {
		detail := evaluated.ExceptionDetails.Text
		if evaluated.ExceptionDetails.Exception != nil && evaluated.ExceptionDetails.Exception.Description != "" {
			detail = evaluated.ExceptionDetails.Exception.Description
		}
		return empty, fmt.Errorf("page geometry script failed: %s", detail)
	}
	var observed verifyGeometryProbeResult
	if err := json.Unmarshal(evaluated.Result.Value, &observed); err != nil {
		return empty, fmt.Errorf("geometry result is not readable: %w", err)
	}
	return observed, nil
}

// waitDevToolsPort reads the port Chromium writes into its profile when asked
// for an ephemeral debugging port.
func waitDevToolsPort(ctx context.Context, dir string, exited <-chan struct{}, waitMu *sync.Mutex, waitErr *error) (int, error) {
	path := filepath.Join(dir, "DevToolsActivePort")
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if data, err := os.ReadFile(path); err == nil {
			line := strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
			if port, parseErr := strconv.Atoi(line); parseErr == nil && port > 0 && port <= 65535 {
				return port, nil
			}
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("browser did not expose a DevTools port: %w", ctx.Err())
		case <-exited:
			waitMu.Lock()
			err := waitErr
			waitMu.Unlock()
			return 0, fmt.Errorf("browser exited before exposing a DevTools port: %v", err)
		case <-ticker.C:
		}
	}
}

// newCDPTarget creates a blank page target and returns its WebSocket URL.
// Chrome requires PUT for /json/new; the GET fallback keeps compatibility with
// older builds.
func newCDPTarget(ctx context.Context, port int) (string, error) {
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/json/new?about:blank", port)
	client := &http.Client{Timeout: 5 * time.Second}
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, nil)
	if err != nil {
		return "", err
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	if response.StatusCode == http.StatusMethodNotAllowed {
		_ = response.Body.Close()
		request, err = http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return "", err
		}
		response, err = client.Do(request)
		if err != nil {
			return "", err
		}
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("create target: status %d", response.StatusCode)
	}
	var target struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&target); err != nil {
		return "", fmt.Errorf("read target: %w", err)
	}
	if target.WebSocketDebuggerURL == "" {
		return "", errors.New("target has no WebSocket URL")
	}
	return target.WebSocketDebuggerURL, nil
}

// cdpClient is a minimal RFC 6455 WebSocket client for the DevTools protocol.
// It deliberately has no dependency: the geometry probe needs one loopback
// connection and a handful of JSON messages.
type cdpClient struct {
	conn   net.Conn
	reader *bufio.Reader
	nextID int
	events []cdpMessage
}

type cdpMessage struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *cdpProtocolErr `json:"error,omitempty"`
}

type cdpProtocolErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type cdpEvaluateResult struct {
	Result struct {
		Value json.RawMessage `json:"value"`
	} `json:"result"`
	ExceptionDetails *struct {
		Text      string `json:"text"`
		Exception *struct {
			Description string `json:"description"`
		} `json:"exception"`
	} `json:"exceptionDetails"`
}

func dialCDP(ctx context.Context, rawURL string, timeout time.Duration) (*cdpClient, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if parsed.Scheme != "ws" || parsed.Host == "" {
		return nil, fmt.Errorf("unsupported DevTools URL %q", rawURL)
	}
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", parsed.Host)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	_ = conn.SetDeadline(deadline)

	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		_ = conn.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	handshake := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		parsed.RequestURI(), parsed.Host, key)
	if _, err := conn.Write([]byte(handshake)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet, URL: parsed})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, fmt.Errorf("DevTools handshake: status %d", response.StatusCode)
	}
	expected := base64.StdEncoding.EncodeToString(sha1Sum([]byte(key + cdpWebSocketGUID)))
	if response.Header.Get("Sec-WebSocket-Accept") != expected {
		_ = conn.Close()
		return nil, errors.New("DevTools handshake: invalid accept key")
	}
	return &cdpClient{conn: conn, reader: reader}, nil
}

func sha1Sum(data []byte) []byte {
	sum := sha1.Sum(data)
	return sum[:]
}

func (c *cdpClient) Close() { _ = c.conn.Close() }

// call sends one command and reads until its response, retaining any events
// that arrive before it so waitEvent can still see them.
func (c *cdpClient) call(method string, params any, result any) error {
	c.nextID++
	id := c.nextID
	message := map[string]any{"id": id, "method": method}
	if params != nil {
		message["params"] = params
	}
	payload, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if err := c.writeFrame(0x1, payload); err != nil {
		return err
	}
	for {
		msg, err := c.readMessage()
		if err != nil {
			return err
		}
		if msg.ID == id {
			if msg.Error != nil {
				return fmt.Errorf("%s: %s", method, msg.Error.Message)
			}
			if result != nil && len(msg.Result) > 0 {
				if err := json.Unmarshal(msg.Result, result); err != nil {
					return err
				}
			}
			return nil
		}
		if msg.Method != "" {
			c.events = append(c.events, msg)
		}
	}
}

// waitEvent waits for one protocol event, checking events already seen during
// a previous call first.
func (c *cdpClient) waitEvent(method string) error {
	for index, event := range c.events {
		if event.Method == method {
			c.events = append(c.events[:index], c.events[index+1:]...)
			return nil
		}
	}
	for {
		msg, err := c.readMessage()
		if err != nil {
			return err
		}
		if msg.Method == method {
			return nil
		}
		if msg.Method != "" {
			c.events = append(c.events, msg)
		}
	}
}

func (c *cdpClient) readMessage() (cdpMessage, error) {
	payload, err := c.readFrame()
	if err != nil {
		return cdpMessage{}, err
	}
	var message cdpMessage
	if err := json.Unmarshal(payload, &message); err != nil {
		return cdpMessage{}, fmt.Errorf("DevTools message: %w", err)
	}
	return message, nil
}

func (c *cdpClient) readFrame() ([]byte, error) {
	var message []byte
	for {
		var header [2]byte
		if _, err := io.ReadFull(c.reader, header[:]); err != nil {
			return nil, err
		}
		fin := header[0]&0x80 != 0
		opcode := header[0] & 0x0f
		masked := header[1]&0x80 != 0
		length := int64(header[1] & 0x7f)
		switch length {
		case 126:
			var extended [2]byte
			if _, err := io.ReadFull(c.reader, extended[:]); err != nil {
				return nil, err
			}
			length = int64(binary.BigEndian.Uint16(extended[:]))
		case 127:
			var extended [8]byte
			if _, err := io.ReadFull(c.reader, extended[:]); err != nil {
				return nil, err
			}
			unsigned := binary.BigEndian.Uint64(extended[:])
			if unsigned > cdpMaxMessageBytes {
				return nil, fmt.Errorf("DevTools frame exceeds %d bytes", cdpMaxMessageBytes)
			}
			length = int64(unsigned)
		}
		if length < 0 || int64(len(message))+length > cdpMaxMessageBytes {
			return nil, fmt.Errorf("DevTools frame exceeds %d bytes", cdpMaxMessageBytes)
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(c.reader, mask[:]); err != nil {
				return nil, err
			}
		}
		data := make([]byte, length)
		if _, err := io.ReadFull(c.reader, data); err != nil {
			return nil, err
		}
		if masked {
			for index := range data {
				data[index] ^= mask[index%4]
			}
		}
		switch opcode {
		case 0x8:
			return nil, io.EOF
		case 0x9:
			if err := c.writeFrame(0xA, data); err != nil {
				return nil, err
			}
			continue
		case 0xA:
			continue
		case 0x0, 0x1, 0x2:
			message = append(message, data...)
			if fin {
				return message, nil
			}
		default:
			return nil, fmt.Errorf("DevTools frame opcode %d is unsupported", opcode)
		}
	}
}

func (c *cdpClient) writeFrame(opcode byte, payload []byte) error {
	header := make([]byte, 0, 14)
	header = append(header, 0x80|opcode)
	switch {
	case len(payload) < 126:
		header = append(header, 0x80|byte(len(payload)))
	case len(payload) <= 0xffff:
		header = append(header, 0x80|126, byte(len(payload)>>8), byte(len(payload)))
	default:
		header = append(header, 0x80|127)
		var extended [8]byte
		binary.BigEndian.PutUint64(extended[:], uint64(len(payload)))
		header = append(header, extended[:]...)
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	header = append(header, mask[:]...)
	masked := make([]byte, len(payload))
	for index := range payload {
		masked[index] = payload[index] ^ mask[index%4]
	}
	if _, err := c.conn.Write(header); err != nil {
		return err
	}
	_, err := c.conn.Write(masked)
	return err
}

// geometryExpression evaluates layout after fonts settle and two animation
// frames. The rect map and visible text are returned together so a contains
// assertion observes the same document the measurements came from.
func geometryExpression(selectors []string, motion *verifyMotionSpec) string {
	encoded, _ := json.Marshal(selectors)
	motionScript := "null"
	if motion != nil {
		spec, _ := json.Marshal(map[string]any{
			"selector":  motion.Selector,
			"property":  motion.Property,
			"samples":   motion.Samples,
			"tolerance": motion.Tolerance,
			"cover":     motion.Cover,
			"items":     motion.Items,
			"maxGap":    motion.MaxGap,
		})
		motionScript = `(async function(spec){` +
			// The timeline is sampled through the Web Animations API, so the
			// result does not depend on wall-clock timing or a resize.
			`var el=document.querySelector(spec.selector);` +
			`var m={exists:false,found:false,infinite:false,duration:0,samples:[],coverage:[]};` +
			`if(!el){return m;}` +
			`m.exists=true;` +
			`if(!el.getAnimations){return m;}` +
			`var prop=spec.property||'transform';` +
			`var camel=prop.replace(/-([a-z])/g,function(_,c){return c.toUpperCase();});` +
			`var anims=el.getAnimations();` +
			`var chosen=null,fallback=null;` +
			`for(var j=0;j<anims.length;j++){` +
			`var a=anims[j];if(!a.effect){continue;}` +
			`var t=a.effect.getComputedTiming();` +
			`if(typeof t.duration!=='number'||!(t.duration>0)){continue;}` +
			`if(!fallback){fallback={a:a,t:t};}` +
			`var keys=[];` +
			`try{keys=a.effect.getKeyframes();}catch(e){}` +
			`for(var k=0;k<keys.length;k++){` +
			`if(Object.prototype.hasOwnProperty.call(keys[k],prop)||Object.prototype.hasOwnProperty.call(keys[k],camel)){chosen={a:a,t:t};break;}` +
			`}` +
			`if(chosen){break;}` +
			`}` +
			`if(!chosen){chosen=fallback;}` +
			`if(!chosen){return m;}` +
			`var duration=chosen.t.duration;` +
			`var delay=(typeof chosen.t.delay==='number')?chosen.t.delay:0;` +
			`var n=spec.samples||5;` +
			// An infinite animation wraps at currentTime == duration, so the
			// endpoint sample would read the next iteration's first frame (the
			// same value as the start). Sampling a microsecond before the wrap
			// reads the end of the cycle the user actually sees.
			`var eps=Math.min(1,Math.max(1e-6,duration*1e-6));` +
			`m.found=true;m.infinite=(chosen.t.iterations===Infinity);m.duration=duration;` +
			// A CSS animation can still be pending when the probe runs, especially
			// after the page pauses every animation at currentTime zero. Setting
			// currentTime on a pending animation is ignored, so the sampler read
			// the base style for every phase of a scale transform. Wait for the
			// animation to be ready before pausing and seeking it.
			`await chosen.a.ready;` +
			`chosen.a.pause();` +
			`var covered=function(progress){` +
			`var vp=document.querySelector(spec.cover);` +
			`if(!vp){return {progress:progress,covered:false,gap:-1};}` +
			`var vr=vp.getBoundingClientRect();` +
			// A cover's CSS mask can fade its edges or cut a hole in the
			// middle. The DOM box still spans the full viewport, so clipping
			// items to the box counts a card under a transparent region as
			// coverage. Measure the painted regions instead: consecutive mask
			// stops that are both fully opaque bound a painted interval, and
			// the blank between the box edge and an interval, or between two
			// intervals, is a real gap.
			`var fullLeft=vr.left,fullRight=vr.right;` +
			`var regions=[[fullLeft,fullRight]];` +
			`var maskGap=0;` +
			`var vcs=getComputedStyle(vp);` +
			`var vmask=((vcs.maskImage&&vcs.maskImage!=='none')?vcs.maskImage:((vcs.webkitMaskImage&&vcs.webkitMaskImage!=='none')?vcs.webkitMaskImage:''));` +
			`if(vmask.indexOf('linear-gradient')===0){` +
			// A vertical gradient does not create a horizontal blank, and a
			// radial or image mask has no stop list this measurement can read.
			// Only a horizontal linear gradient contributes painted intervals.
			`var dir=((vmask.split('(')[1]||'').split(',')[0]||'').trim().toLowerCase();` +
			`if(/^(?:to\s+(?:right|left)|90deg|270deg|-90deg)$/.test(dir)){` +
			`var reverse=/^(?:to\s+left|270deg|-90deg)$/.test(dir);` +
			`var w=vr.width>0?vr.width:1;` +
			`var stops=[];var mre=/(rgba?\([^)]*\)|#[0-9a-fA-F]{3,8}|transparent)\s+([^,]+)/g;var mm;` +
			`while((mm=mre.exec(vmask))){` +
			`var col=mm[1].toLowerCase();var raw=mm[2].trim().toLowerCase();var at=NaN;` +
			`if(/^-?[\d.]+%$/.test(raw)){at=parseFloat(raw)/100;}` +
			`else if(/^-?[\d.]+px$/.test(raw)){at=parseFloat(raw)/w;}` +
			`else if(/^-?[\d.]+$/.test(raw)){at=parseFloat(raw)/w;}` +
			`else{var cm=raw.match(/^calc\(\s*([\d.]+)%\s*([+-])\s*([\d.]+)px\s*\)$/);` +
			`if(cm){at=parseFloat(cm[1])/100+(cm[2]==='-'?-1:1)*parseFloat(cm[3])/w;}}` +
			`if(isNaN(at)){continue;}` +
			`var alpha=1;var am=col.match(/rgba?\(([^)]*)\)/);` +
			`if(am){var parts=am[1].split(',');` +
			`if(parts.length===4){alpha=parseFloat(parts[3]);}` +
			`else if(parts.length===1){var slash=am[1].split('/');if(slash.length===2){alpha=parseFloat(slash[1]);}}}` +
			`else if(col==='transparent'){alpha=0;}` +
			`else if(col.length===9){alpha=parseInt(col.slice(7,9),16)/255;}` +
			`if(reverse){at=1-at;}` +
			`stops.push({at:at,alpha:alpha});` +
			`}` +
			`stops.sort(function(a,b){return a.at-b.at;});` +
			`var painted=[];` +
			`for(var q=1;q<stops.length;q++){` +
			`if(stops[q-1].alpha>0.99&&stops[q].alpha>0.99&&stops[q].at>stops[q-1].at){` +
			`painted.push([fullLeft+w*stops[q-1].at,fullLeft+w*stops[q].at]);` +
			`}` +
			`}` +
			`if(painted.length){` +
			`regions=painted;` +
			// A mask blank is not layout spacing: a fully transparent edge or
			// hole hides content even when the gap tolerance would allow it.
			`for(var q=0;q<painted.length;q++){` +
			`maskGap=Math.max(maskGap,painted[q][0]-fullLeft,fullRight-painted[q][1]);` +
			`if(q>0){maskGap=Math.max(maskGap,painted[q][0]-painted[q-1][1]);}` +
			`}` +
			`}` +
			`}` +
			`}` +
			`var nodes=document.querySelectorAll(spec.items);` +
			`var spans=[];` +
			`for(var q=0;q<nodes.length;q++){` +
			`var r=nodes[q].getBoundingClientRect();` +
			`if(!(r.width>0)){continue;}` +
			`for(var z=0;z<regions.length;z++){` +
			`var l=Math.max(r.left,regions[z][0]),rr=Math.min(r.right,regions[z][1]);` +
			`if(rr>l){spans.push([l,rr]);}` +
			`}` +
			`}` +
			`spans.sort(function(a,b){return a[0]-b[0];});` +
			`if(!spans.length){return {progress:progress,covered:false,gap:Math.max(vr.width,maskGap),maskGap:maskGap};}` +
			`var gap=Math.max(0,spans[0][0]-fullLeft);` +
			`var end=spans[0][1];` +
			`for(var q=1;q<spans.length;q++){` +
			`if(spans[q][0]>end){gap=Math.max(gap,spans[q][0]-end);}` +
			`if(spans[q][1]>end){end=spans[q][1];}` +
			`}` +
			`gap=Math.max(gap,fullRight-end);` +
			`return {progress:progress,covered:(gap<=spec.maxGap&&maskGap<=0.5),gap:Math.max(gap,maskGap),maskGap:maskGap};` +
			`};` +
			`for(var i=0;i<n;i++){` +
			`var at=delay+duration*(i/(n-1));` +
			`if(i===n-1){at=delay+duration-eps;}` +
			`chosen.a.currentTime=at;` +
			// Reading layout forces the style recalc that applies the new
			// animation time before getComputedStyle samples it.
			`void el.offsetWidth;` +
			`var cs=getComputedStyle(el);` +
			`var value=(cs.getPropertyValue(prop)||cs.transform||'none').trim();` +
			`m.samples.push({progress:i/(n-1),value:value});` +
			`if(spec.cover&&spec.items){m.coverage.push(covered(i/(n-1)));}` +
			`}` +
			`chosen.a.currentTime=delay;` +
			`return m;` +
			`})(` + string(spec) + `)`
	}
	return `(async function(){` +
		`if(document.fonts&&document.fonts.ready){try{await Promise.race([document.fonts.ready,new Promise(function(r){setTimeout(r,5000);})]);}catch(e){}}` +
		`await new Promise(function(r){requestAnimationFrame(function(){requestAnimationFrame(r);});});` +
		// Boxes are measured at a fixed phase. Without this, a moving track
		// reports whatever x its animation happened to reach, and the same
		// plan produces different numbers on every run.
		`try{document.getAnimations().forEach(function(a){a.pause();a.currentTime=0;});}catch(e){}` +
		`var s=` + string(encoded) + `;var rects={};` +
		`for(var i=0;i<s.length;i++){` +
		`var e=document.querySelector(s[i]);` +
		`if(!e){rects[s[i]]=null;continue;}` +
		`var r=e.getBoundingClientRect();` +
		`rects[s[i]]={x:r.x,y:r.y,left:r.left,top:r.top,right:r.right,bottom:r.bottom,width:r.width,height:r.height};` +
		`}` +
		`var text=document.body?document.body.innerText:'';` +
		`if(text.length>200000){text=text.slice(0,200000);}` +
		`var styles={};` +
		`for(var i=0;i<s.length;i++){` +
		`var se=document.querySelector(s[i]);` +
		`if(!se){continue;}` +
		`var cs=getComputedStyle(se);` +
		`var mask=(cs.getPropertyValue('mask-image')||'').trim();` +
		`var webkitMask=(cs.getPropertyValue('-webkit-mask-image')||'').trim();` +
		`styles[s[i]]={maskImage:mask,webkitMaskImage:webkitMask,opacity:parseFloat(cs.opacity||'1'),borderRadius:cs.borderRadius||'',backgroundImage:cs.backgroundImage||''};` +
		`}` +
		`var fonts={family:'',loaded:true,status:'',faces:[]};` +
		`try{var ff=getComputedStyle(document.body).fontFamily||'';var first=(ff.split(',')[0]||'').replace(/["']/g,'').trim();fonts.family=first;if(first&&document.fonts){var faces=[];document.fonts.forEach(function(f){if((f.family||'').replace(/["']/g,'')===first){faces.push(f.family+':'+f.status);}});fonts.faces=faces;fonts.loaded=faces.length===0||faces.some(function(x){return x.slice(-7)===':loaded';});fonts.status=document.fonts.status;}}catch(e){}` +
		`var motion=await ` + motionScript + `;` +
		`return {rects:rects,text:text,motion:motion,fonts:fonts,styles:styles};` +
		`})()`
}
