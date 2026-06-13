import { Loader2, Monitor, MonitorX, RefreshCw } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';

import { Button } from '@/components/ui/button';
import { useBrowserActionAddedSubscription } from '@/graphql/types';
import { cn } from '@/lib/utils';
import { baseUrl } from '@/models/api';

interface ApiErrorEnvelope {
    code?: string;
    error?: string;
    msg?: string;
    status: 'error';
}

interface ApiSuccessEnvelope<T> {
    data: T;
    status: 'success';
}

interface BrowserCursor {
    x: number;
    y: number;
}

interface BrowserViewPayload {
    bootstrapped: boolean;
    connected: boolean;
    cursor?: BrowserCursor;
    eligible: boolean;
    error?: string;
    screenshot?: string;
    success: boolean;
    title?: string;
    url?: string;
}

interface LiveAction {
    label: string;
    type: string;
}

interface LiveBrowserViewProps {
    flowId: number | string;
    isActive?: boolean;
}

/** Formats a live browser action into a short badge label. */
function formatLiveAction(action: { text: null | string; type: string; x: number; y: number }): string {
    switch (action.type) {
        case 'click':
            return `click (${action.x}, ${action.y})`;
        case 'navigate':
            return action.text ? `navigate ${action.text}` : 'navigate';
        case 'scroll':
            return action.text ? `scroll ${action.text}` : 'scroll';
        case 'type':
            return action.text ? `type "${action.text}"` : 'type';
        default:
            return action.type;
    }
}

const VIEWPORT_W = 1280;
const VIEWPORT_H = 720;
const POLL_INTERVAL_MS = 1800;

export function LiveBrowserView({ flowId, isActive = true }: LiveBrowserViewProps) {
    const [data, setData] = useState<BrowserViewPayload | null>(null);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState<null | string>(null);
    const [connected, setConnected] = useState(false);
    const [fadeKey, setFadeKey] = useState(0);
    const [hasFetchedOnce, setHasFetchedOnce] = useState(false);
    const intervalRef = useRef<null | ReturnType<typeof setInterval>>(null);
    const prevUrlRef = useRef('');
    const lastGoodPayloadRef = useRef<BrowserViewPayload | null>(null);
    const autoReinitUsedRef = useRef(false);

    // Live action telegraphing: the browser_act_loop emits a browser_action event
    // BEFORE executing each step, so we move the cursor to the target ahead of the
    // next screenshot poll and surface what the agent is about to do.
    const [liveCursor, setLiveCursor] = useState<BrowserCursor | null>(null);
    const [liveAction, setLiveAction] = useState<LiveAction | null>(null);

    useBrowserActionAddedSubscription({
        onData: ({ data }) => {
            const action = data.data?.browserActionAdded;

            if (!action) {
                return;
            }

            setLiveAction({ label: formatLiveAction(action), type: action.type });

            // Only click carries meaningful viewport coordinates worth animating to.
            if (action.type === 'click' && (action.x !== 0 || action.y !== 0)) {
                setLiveCursor({ x: action.x, y: action.y });
            }
        },
        skip: !isActive,
        variables: { flowId: String(flowId) },
    });

    const ensureSession = useCallback(async () => {
        return requestBrowserPayload<BrowserViewPayload>(`${baseUrl}/flows/${flowId}/browser/session`, {
            method: 'POST',
        });
    }, [flowId]);

    const fetchState = useCallback(async () => {
        return requestBrowserPayload<BrowserViewPayload>(`${baseUrl}/flows/${flowId}/browser/state`);
    }, [flowId]);

    const fetchScreenshot = useCallback(async () => {
        return requestBrowserPayload<BrowserViewPayload>(`${baseUrl}/flows/${flowId}/browser/screenshot`);
    }, [flowId]);

    const applyPayload = useCallback((payload: BrowserViewPayload) => {
        setData(payload);
        setConnected(payload.connected);
        setError(payload.connected ? null : (payload.error ?? 'Browser server unavailable'));
        setHasFetchedOnce(true);

        if (payload.screenshot) {
            lastGoodPayloadRef.current = payload;
        }

        if (payload.url && payload.url !== prevUrlRef.current) {
            prevUrlRef.current = payload.url;
            setFadeKey((key) => key + 1);
        }
    }, []);

    const refreshBrowser = useCallback(
        async ({ allowAutoReinit, bootstrap }: { allowAutoReinit: boolean; bootstrap: boolean }) => {
            setLoading(true);

            try {
                let state = bootstrap ? await ensureSession() : await fetchState();

                if (!state.connected && allowAutoReinit && !autoReinitUsedRef.current) {
                    autoReinitUsedRef.current = true;
                    state = await ensureSession();
                }

                if (!state.connected) {
                    applyPayload(state);

                    return;
                }

                const screenshot = await fetchScreenshot();
                applyPayload({
                    ...state,
                    ...screenshot,
                    bootstrapped: state.bootstrapped,
                    connected: state.connected,
                    cursor: screenshot.cursor ?? state.cursor,
                    eligible: state.eligible,
                    error: screenshot.error ?? state.error,
                    title: screenshot.title ?? state.title,
                    url: screenshot.url ?? state.url,
                });
            } catch (err: unknown) {
                setHasFetchedOnce(true);
                setError(err instanceof Error ? err.message : 'Failed to reach browser server');

                if (!lastGoodPayloadRef.current) {
                    setConnected(false);
                }
            } finally {
                setLoading(false);
            }
        },
        [applyPayload, ensureSession, fetchScreenshot, fetchState],
    );

    const handleRetry = useCallback(async () => {
        autoReinitUsedRef.current = false;
        await refreshBrowser({ allowAutoReinit: true, bootstrap: true });
    }, [refreshBrowser]);

    useEffect(() => {
        setData(null);
        setLoading(true);
        setError(null);
        setConnected(false);
        setHasFetchedOnce(false);
        setFadeKey(0);
        prevUrlRef.current = '';
        lastGoodPayloadRef.current = null;
        autoReinitUsedRef.current = false;
        setLiveCursor(null);
        setLiveAction(null);
    }, [flowId]);

    useEffect(() => {
        void refreshBrowser({ allowAutoReinit: true, bootstrap: true });

        return () => {
            if (intervalRef.current) {
                clearInterval(intervalRef.current);
                intervalRef.current = null;
            }
        };
    }, [refreshBrowser]);

    useEffect(() => {
        if (intervalRef.current) {
            clearInterval(intervalRef.current);
            intervalRef.current = null;
        }

        if (!isActive) {
            return;
        }

        intervalRef.current = setInterval(() => {
            void refreshBrowser({ allowAutoReinit: true, bootstrap: false });
        }, POLL_INTERVAL_MS);

        return () => {
            if (intervalRef.current) {
                clearInterval(intervalRef.current);
                intervalRef.current = null;
            }
        };
    }, [isActive, refreshBrowser]);

    if (!hasFetchedOnce && loading) {
        return (
            <div className="flex h-full flex-col items-center justify-center gap-3 text-center">
                <Loader2 className="text-muted-foreground/40 size-12 animate-spin" />
                <p className="text-muted-foreground text-sm font-medium">Connecting browser...</p>
            </div>
        );
    }

    if (!connected && !loading && !lastGoodPayloadRef.current) {
        return (
            <div className="flex h-full flex-col items-center justify-center gap-3 text-center">
                <MonitorX className="text-muted-foreground/40 size-12" />
                <p className="text-muted-foreground text-sm font-medium">Browser not connected</p>
                <p className="text-muted-foreground/60 max-w-xs text-xs">
                    {error ??
                        'Set PLAYWRIGHT_SERVER_URL in your environment and restart to enable the live browser view.'}
                </p>
                <Button
                    className="mt-2 gap-2"
                    onClick={() => {
                        void handleRetry();
                    }}
                    size="sm"
                    type="button"
                    variant="outline"
                >
                    <RefreshCw className="size-3.5" />
                    Retry
                </Button>
            </div>
        );
    }

    const viewData = data ?? lastGoodPayloadRef.current;
    // Prefer the live action cursor (telegraphed before the action runs) over the
    // cursor reported by the polled screenshot state.
    const effectiveCursor = liveCursor ?? viewData?.cursor;
    const cursorLeft =
        effectiveCursor !== undefined ? `${((effectiveCursor.x / VIEWPORT_W) * 100).toFixed(2)}%` : undefined;
    const cursorTop =
        effectiveCursor !== undefined ? `${((effectiveCursor.y / VIEWPORT_H) * 100).toFixed(2)}%` : undefined;

    return (
        <div className="flex h-full flex-col overflow-hidden">
            <div className="bg-muted/80 flex shrink-0 items-center gap-2 border-b px-3 py-1.5 text-xs backdrop-blur">
                <div className="flex items-center gap-1">
                    <div className="size-2.5 rounded-full bg-red-500/70" />
                    <div className="size-2.5 rounded-full bg-yellow-500/70" />
                    <div className="size-2.5 rounded-full bg-green-500/70" />
                </div>

                <div className="bg-background text-muted-foreground mx-2 flex flex-1 items-center gap-1.5 truncate rounded px-2 py-0.5 text-[11px]">
                    <Monitor className="text-muted-foreground/60 size-3 shrink-0" />
                    <span className="truncate">{viewData?.url ?? 'about:blank'}</span>
                </div>

                <div className="flex shrink-0 items-center gap-1.5">
                    {loading ? (
                        <Loader2 className="text-muted-foreground size-3 animate-spin" />
                    ) : connected ? (
                        <span className="animate-pulse text-[10px] font-semibold text-green-500">LIVE</span>
                    ) : (
                        <span className="text-[10px] font-semibold text-amber-500">OFFLINE</span>
                    )}
                    <Button
                        className="size-5 rounded p-0"
                        onClick={() => {
                            void handleRetry();
                        }}
                        size="icon-sm"
                        title="Refresh screenshot"
                        type="button"
                        variant="ghost"
                    >
                        <RefreshCw className="size-3" />
                    </Button>
                </div>
            </div>

            {viewData?.title && (
                <div className="bg-background/60 text-muted-foreground truncate border-b px-3 py-1 text-[10px]">
                    {viewData.title}
                </div>
            )}

            <div className="relative flex-1 overflow-hidden">
                {viewData?.screenshot ? (
                    <img
                        alt="Live browser view"
                        className={cn(
                            'absolute inset-0 h-full w-full object-cover object-top',
                            'transition-opacity duration-300 ease-in-out',
                            loading ? 'opacity-70' : 'opacity-100',
                        )}
                        key={fadeKey}
                        src={`data:image/png;base64,${viewData.screenshot}`}
                    />
                ) : (
                    <div className="bg-muted/30 absolute inset-0 flex items-center justify-center">
                        <Loader2 className="text-muted-foreground size-8 animate-spin" />
                    </div>
                )}

                {viewData?.url === 'about:blank' && (
                    <div className="bg-background/80 text-muted-foreground absolute right-3 bottom-3 rounded-md px-3 py-2 text-xs shadow-sm backdrop-blur">
                        Browser ready, waiting for the agent to navigate.
                    </div>
                )}

                {liveAction && (
                    <div className="absolute top-3 left-3 flex items-center gap-1.5 rounded-md bg-blue-600/85 px-2.5 py-1 text-[11px] font-medium text-white shadow-sm backdrop-blur">
                        <span className="size-1.5 animate-pulse rounded-full bg-white" />
                        {liveAction.label}
                    </div>
                )}

                {cursorLeft && cursorTop && effectiveCursor && (
                    <div
                        className="pointer-events-none absolute transition-all duration-200 ease-out"
                        style={{ left: cursorLeft, top: cursorTop, transform: 'translate(-2px, -2px)' }}
                    >
                        <div className="absolute -top-1 -left-1 size-4 animate-ping rounded-full bg-blue-400/50" />
                        <svg
                            className="drop-shadow-lg"
                            fill="none"
                            height="22"
                            viewBox="0 0 24 24"
                            width="22"
                            xmlns="http://www.w3.org/2000/svg"
                        >
                            <path
                                d="M4 4L20 12L13 13L10 20L4 4Z"
                                fill="white"
                                stroke="#1e40af"
                                strokeLinejoin="round"
                                strokeWidth="1.8"
                            />
                        </svg>
                    </div>
                )}
            </div>
        </div>
    );
}

async function requestBrowserPayload<T>(url: string, init?: RequestInit): Promise<T> {
    const response = await fetch(url, {
        credentials: 'include',
        ...init,
    });

    const json = (await response.json()) as ApiErrorEnvelope | ApiSuccessEnvelope<T> | T;

    if (!response.ok) {
        if (typeof json === 'object' && json !== null && 'status' in json && json.status === 'error') {
            throw new Error(json.error ?? json.msg ?? `HTTP ${response.status}`);
        }

        throw new Error(`HTTP ${response.status}`);
    }

    if (typeof json === 'object' && json !== null && 'status' in json && json.status === 'success') {
        return json.data;
    }

    return json as T;
}

export default LiveBrowserView;
