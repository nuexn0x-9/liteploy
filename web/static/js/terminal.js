/**
 * LITEPLOY — Interactive Web Terminal Client (xterm.js + RFC 6455 WebSocket)
 */
(function (global) {
    'use strict';

    function mountTerminal(opts) {
        const containerEl = document.getElementById(opts.containerId);
        if (!containerEl || typeof Terminal === 'undefined') return null;

        const statusEl = document.getElementById(opts.statusId);
        const shellSelect = document.getElementById(opts.shellSelectId);
        const connectBtn = document.getElementById(opts.connectBtnId);
        const disconnectBtn = document.getElementById(opts.disconnectBtnId);
        const clearBtn = document.getElementById(opts.clearBtnId);
        const fontDecBtn = document.getElementById(opts.fontDecBtnId);
        const fontIncBtn = document.getElementById(opts.fontIncBtnId);

        let fontSize = 13;
        const term = new Terminal({
            cursorBlink: true,
            fontSize: fontSize,
            fontFamily: "'JetBrains Mono', Consolas, Monaco, monospace",
            lineHeight: 1.3,
            scrollback: 5000,
            theme: {
                background: '#141720',
                foreground: '#E2E8F0',
                cursor: '#86D293',
                cursorAccent: '#141720',
                selectionBackground: 'rgba(98, 86, 202, 0.45)',
                black: '#1E1C27',
                red: '#F87171',
                green: '#86D293',
                yellow: '#FCD34D',
                blue: '#818CF8',
                magenta: '#C084FC',
                cyan: '#67E8F9',
                white: '#E2E8F0',
                brightBlack: '#64748B',
                brightRed: '#FCA5A5',
                brightGreen: '#A3E635',
                brightYellow: '#FDE68A',
                brightBlue: '#A5B4FC',
                brightMagenta: '#D8B4FE',
                brightCyan: '#A5F3FC',
                brightWhite: '#FFFFFF'
            }
        });

        const fitAddon = new FitAddon.FitAddon();
        term.loadAddon(fitAddon);
        term.open(containerEl);
        fitAddon.fit();

        let ws = null;
        let intentionalClose = false;

        function setStatus(state, label) {
            if (!statusEl) return;
            statusEl.className = 'status-badge ' + (
                state === 'connected' ? 'status-running' :
                state === 'connecting' ? 'status-deploying' :
                'status-stopped'
            );
            statusEl.textContent = label;
            if (connectBtn) {
                connectBtn.textContent = state === 'connected' ? '↻ RECONNECT' : '▶ CONNECT';
            }
            if (disconnectBtn) {
                disconnectBtn.disabled = state === 'disconnected';
            }
        }

        function sendResize(cols, rows) {
            if (ws && ws.readyState === WebSocket.OPEN) {
                ws.send(JSON.stringify({ type: 'resize', cols: cols, rows: rows }));
            }
        }

        function connect() {
            if (ws) {
                intentionalClose = true;
                try { ws.close(); } catch (_) {}
                ws = null;
            }
            intentionalClose = false;
            fitAddon.fit();

            const shell = shellSelect ? shellSelect.value : 'auto';
            const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
            const wsUrl = proto + '//' + window.location.host +
                '/api/applications/' + encodeURIComponent(opts.appId) +
                '/terminal/ws?shell=' + encodeURIComponent(shell) +
                '&cols=' + term.cols + '&rows=' + term.rows;

            setStatus('connecting', 'CONNECTING');
            term.writeln('\x1b[90m[liteploy] Connecting to container shell (' + shell + ')...\x1b[0m');

            ws = new WebSocket(wsUrl);
            ws.binaryType = 'arraybuffer';

            ws.onopen = function () {
                setStatus('connected', 'CONNECTED');
                fitAddon.fit();
                sendResize(term.cols, term.rows);
                term.focus();
            };

            ws.onmessage = function (ev) {
                if (ev.data instanceof ArrayBuffer) {
                    term.write(new Uint8Array(ev.data));
                } else if (typeof ev.data === 'string') {
                    term.write(ev.data);
                }
            };

            ws.onerror = function () {
                term.writeln('\r\n\x1b[31m[liteploy] WebSocket connection error.\x1b[0m');
            };

            ws.onclose = function (ev) {
                setStatus('disconnected', 'DISCONNECTED');
                if (!intentionalClose && ev.code !== 1000) {
                    term.writeln('\r\n\x1b[33m[liteploy] Connection closed (code ' + ev.code + '). Click RECONNECT to resume.\x1b[0m');
                }
                ws = null;
            };
        }

        function disconnect() {
            if (ws) {
                intentionalClose = true;
                ws.close(1000, 'user disconnect');
                ws = null;
                setStatus('disconnected', 'DISCONNECTED');
                term.writeln('\r\n\x1b[90m[liteploy] Disconnected.\x1b[0m');
            }
        }

        term.onData(function (data) {
            if (ws && ws.readyState === WebSocket.OPEN) {
                ws.send(JSON.stringify({ type: 'input', data: data }));
            }
        });

        term.onResize(function (size) {
            sendResize(size.cols, size.rows);
        });

        let resizeTimer = null;
        function handleResize() {
            clearTimeout(resizeTimer);
            resizeTimer = setTimeout(function () {
                fitAddon.fit();
                sendResize(term.cols, term.rows);
            }, 80);
        }

        window.addEventListener('resize', handleResize);
        if (typeof ResizeObserver !== 'undefined') {
            const ro = new ResizeObserver(handleResize);
            ro.observe(containerEl);
        }

        if (connectBtn) connectBtn.addEventListener('click', connect);
        if (disconnectBtn) disconnectBtn.addEventListener('click', disconnect);
        if (clearBtn) clearBtn.addEventListener('click', function () { term.clear(); term.focus(); });
        if (shellSelect) shellSelect.addEventListener('change', connect);

        if (fontDecBtn) {
            fontDecBtn.addEventListener('click', function () {
                if (fontSize > 10) {
                    fontSize--;
                    term.options.fontSize = fontSize;
                    fitAddon.fit();
                    sendResize(term.cols, term.rows);
                }
            });
        }
        if (fontIncBtn) {
            fontIncBtn.addEventListener('click', function () {
                if (fontSize < 22) {
                    fontSize++;
                    term.options.fontSize = fontSize;
                    fitAddon.fit();
                    sendResize(term.cols, term.rows);
                }
            });
        }

        // Auto-connect immediately on load.
        connect();

        return { term: term, connect: connect, disconnect: disconnect };
    }

    global.LiteployTerminal = { mount: mountTerminal };
}(window));
