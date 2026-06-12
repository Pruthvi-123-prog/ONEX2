import { PlugZap, Save, ShieldCheck } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { api } from '@/lib/axios';

interface NvidiaStatusKey {
    cooling_down_until?: string;
    healthy: boolean;
    label: string;
    last_error?: string;
    last_retry_after?: string;
    last_status_code?: number;
}

interface NvidiaStatusResponse {
    base_url: string;
    configured: boolean;
    default_model: string;
    fast_model: string;
    key_count: number;
    keys: NvidiaStatusKey[];
    last_error?: string;
    provider_status: string;
    reasoning_mode: string;
}

interface RuntimeStatusResponse {
    container_image: string;
    container_name: string;
    error?: string;
    last_healthcheck_at?: string;
    missing: string[];
    nuclei_templates: string;
    tool_paths: Record<string, string>;
    tools: Record<string, string>;
}

function SettingsProviders() {
    const [primaryApiKey, setPrimaryApiKey] = useState('');
    const [secondaryApiKey, setSecondaryApiKey] = useState('');
    const [baseURL, setBaseURL] = useState('https://integrate.api.nvidia.com/v1');
    const [fastModel, setFastModel] = useState('meta/llama-3.1-8b-instruct');
    const [isLoadingStatus, setIsLoadingStatus] = useState(true);
    const [isSaving, setIsSaving] = useState(false);
    const [isTesting, setIsTesting] = useState(false);
    const [reasoningModel, setReasoningModel] = useState('nvidia/llama-3.3-nemotron-super-49b-v1.5');
    const [status, setStatus] = useState<NvidiaStatusResponse | null>(null);
    const [runtimeStatus, setRuntimeStatus] = useState<RuntimeStatusResponse | null>(null);

    const loadStatus = useCallback(async () => {
        setIsLoadingStatus(true);
        try {
            const response = await api.get('/providers/nvidia-status');
            const nextStatus = response.data?.data ?? response.data ?? null;
            setStatus(nextStatus);
            if (nextStatus) {
                setBaseURL(nextStatus.base_url ?? 'https://integrate.api.nvidia.com/v1');
                setReasoningModel(nextStatus.default_model ?? 'nvidia/llama-3.3-nemotron-super-49b-v1.5');
                setFastModel(nextStatus.fast_model ?? 'meta/llama-3.1-8b-instruct');
            }
        } catch {
            setStatus(null);
        }

        try {
            const response = await api.get('/providers/runtime-status');
            const nextRuntimeStatus = response.data?.data ?? response.data ?? null;
            setRuntimeStatus(nextRuntimeStatus);
        } catch {
            setRuntimeStatus(null);
        } finally {
            setIsLoadingStatus(false);
        }
    }, []);

    useEffect(() => {
        void loadStatus();
    }, [loadStatus]);

    const submitSettings = async (testOnly = false) => {
        const apiKeys = [primaryApiKey.trim(), secondaryApiKey.trim()].filter(Boolean);

        if (apiKeys.length === 0 && !status?.configured) {
            toast.error('Please enter at least one NVIDIA API key.');
            return;
        }

        if (testOnly) {
            setIsTesting(true);
        } else {
            setIsSaving(true);
        }

        try {
            await api.post('/providers/nvidia-api-key', {
                apiKeys: apiKeys.length > 0 ? apiKeys : undefined,
                baseUrl: baseURL,
                fastModel,
                reasoningModel,
                testOnly,
            });
            window.dispatchEvent(new Event('providers:refresh'));
            await loadStatus();
            if (!testOnly) {
                setPrimaryApiKey('');
                setSecondaryApiKey('');
                toast.success('NVIDIA NIM settings saved on the server.');
            } else {
                toast.success('NVIDIA NIM connection test passed.');
            }
        } catch {
            toast.error(testOnly ? 'Failed to test NVIDIA NIM connection.' : 'Failed to save NVIDIA NIM settings.');
        } finally {
            setIsSaving(false);
            setIsTesting(false);
        }
    };

    return (
        <div className="mx-auto flex w-full max-w-3xl flex-col gap-6">
            <div className="space-y-2">
                <h2 className="text-2xl font-semibold tracking-tight">ONEX NIM Control</h2>
                <p className="text-muted-foreground text-sm">
                    ONEX Red Team Console runs in NVIDIA-only mode. Configure the NVIDIA NIM endpoint, reasoning model,
                    fast model, and server-side key pool here.
                </p>
            </div>

            <div className="bg-card border-border rounded-xl border p-6 shadow-[0_0_0_1px_rgba(255,31,61,0.08)]">
                <div className="grid gap-4 md:grid-cols-2">
                    <div className="space-y-2 md:col-span-2">
                        <label className="text-sm font-medium">Primary NVIDIA API Key</label>
                        <Input
                            aria-label="Primary NVIDIA API Key"
                            disabled={isSaving || isTesting}
                            onChange={(event) => setPrimaryApiKey(event.target.value)}
                            placeholder="nvapi-..."
                            type="password"
                            value={primaryApiKey}
                        />
                        <div className="text-muted-foreground text-xs">
                            Leave blank to keep the already-saved primary key on the server.
                        </div>
                    </div>

                    <div className="space-y-2 md:col-span-2">
                        <label className="text-sm font-medium">Secondary NVIDIA API Key</label>
                        <Input
                            aria-label="Secondary NVIDIA API Key"
                            disabled={isSaving || isTesting}
                            onChange={(event) => setSecondaryApiKey(event.target.value)}
                            placeholder="nvapi-..."
                            type="password"
                            value={secondaryApiKey}
                        />
                        <div className="text-muted-foreground text-xs">
                            Optional failover key. Leave blank to keep the already-saved secondary key or run with one
                            saved key.
                        </div>
                    </div>

                    <div className="space-y-2">
                        <label className="text-sm font-medium">Base URL</label>
                        <Input
                            disabled={isSaving || isTesting}
                            onChange={(event) => setBaseURL(event.target.value)}
                            value={baseURL}
                        />
                    </div>

                    <div className="space-y-2">
                        <label className="text-sm font-medium">Reasoning Model</label>
                        <Input
                            disabled={isSaving || isTesting}
                            onChange={(event) => setReasoningModel(event.target.value)}
                            value={reasoningModel}
                        />
                    </div>

                    <div className="space-y-2">
                        <label className="text-sm font-medium">Fast Model</label>
                        <Input
                            disabled={isSaving || isTesting}
                            onChange={(event) => setFastModel(event.target.value)}
                            value={fastModel}
                        />
                    </div>

                    <div className="space-y-2">
                        <label className="text-sm font-medium">Provider Status</label>
                        <div className="bg-background border-border rounded-md border px-3 py-2 text-sm capitalize">
                            {isLoadingStatus ? 'Loading...' : (status?.provider_status ?? 'not_configured')}
                        </div>
                    </div>

                    <div className="space-y-2 md:col-span-2">
                        <label className="text-sm font-medium">Last Error</label>
                        <div className="text-muted-foreground bg-background border-border min-h-16 rounded-md border px-3 py-2 text-sm">
                            {status?.last_error || 'No recent NVIDIA provider error.'}
                        </div>
                    </div>

                    <div className="flex justify-end gap-2 md:col-span-2">
                        <Button
                            disabled={isSaving || isTesting}
                            onClick={() => void submitSettings(true)}
                            variant="outline"
                        >
                            <ShieldCheck className="size-4" />
                            {isTesting ? 'Testing...' : 'Test Connection'}
                        </Button>
                        <Button
                            disabled={isSaving || isTesting}
                            onClick={() => void submitSettings(false)}
                            variant="secondary"
                        >
                            <Save className="size-4" />
                            {isSaving ? 'Saving...' : 'Save Settings'}
                        </Button>
                    </div>
                </div>
            </div>

            <div className="bg-card border-border rounded-xl border p-6 shadow-[0_0_0_1px_rgba(255,31,61,0.08)]">
                <div className="flex flex-col gap-3">
                    <div className="flex items-center justify-between gap-4">
                        <div>
                            <h3 className="font-semibold">NIM Provider Status</h3>
                            <p className="text-muted-foreground text-sm">
                                Default model: {status?.default_model ?? 'nvidia/llama-3.3-nemotron-super-49b-v1.5'}
                            </p>
                        </div>
                        <div className="text-sm">
                            {isLoadingStatus ? 'Loading status...' : `${status?.key_count ?? 0} key(s) configured`}
                        </div>
                    </div>

                    {!status?.keys?.length ? (
                        <div className="text-muted-foreground text-sm">
                            {isLoadingStatus ? 'Checking NVIDIA status...' : 'No NVIDIA keys are currently configured.'}
                        </div>
                    ) : (
                        <div className="space-y-2">
                            {status.keys.map((key) => (
                                <div
                                    className="border-border flex items-start justify-between rounded-lg border px-3 py-2"
                                    key={key.label}
                                >
                                    <div>
                                        <div className="flex items-center gap-2 font-medium">
                                            <PlugZap className="size-4 text-red-500" />
                                            {key.label}
                                        </div>
                                        <div className="text-muted-foreground text-xs">
                                            {key.healthy
                                                ? 'Healthy'
                                                : `Cooling down until ${key.cooling_down_until ?? 'later'}`}
                                        </div>
                                    </div>
                                    <div className="text-right text-xs">
                                        {key.last_status_code ? <div>HTTP {key.last_status_code}</div> : null}
                                        {key.last_retry_after ? <div>retry-after {key.last_retry_after}</div> : null}
                                        {key.last_error ? (
                                            <div className="text-muted-foreground max-w-64 truncate">
                                                {key.last_error}
                                            </div>
                                        ) : null}
                                    </div>
                                </div>
                            ))}
                        </div>
                    )}
                </div>
            </div>

            <div className="bg-card border-border rounded-xl border p-6 shadow-[0_0_0_1px_rgba(255,31,61,0.08)]">
                <div className="flex flex-col gap-4">
                    <div className="flex items-center justify-between gap-4">
                        <div>
                            <h3 className="font-semibold">ONEX Runtime</h3>
                            <p className="text-muted-foreground text-sm">
                                Image: {runtimeStatus?.container_image ?? 'onex-runtime:latest'}
                            </p>
                        </div>
                        <div className="text-muted-foreground text-right text-xs">
                            <div>Container: {runtimeStatus?.container_name ?? 'onex-runtime'}</div>
                            <div>
                                Last healthcheck:{' '}
                                {runtimeStatus?.last_healthcheck_at
                                    ? new Date(runtimeStatus.last_healthcheck_at).toLocaleString()
                                    : 'unavailable'}
                            </div>
                        </div>
                    </div>

                    <div className="grid gap-4 md:grid-cols-2">
                        <div className="space-y-2">
                            <div className="text-sm font-medium">Installed Tools</div>
                            <div className="space-y-2">
                                {runtimeStatus?.tools
                                    ? Object.entries(runtimeStatus.tools)
                                          .filter(([, toolStatus]) => toolStatus === 'available')
                                          .sort(([left], [right]) => left.localeCompare(right))
                                          .map(([toolName]) => (
                                              <div
                                                  className="border-border rounded-md border px-3 py-2 text-sm"
                                                  key={toolName}
                                              >
                                                  <div className="font-medium">{toolName}</div>
                                                  <div className="text-muted-foreground text-xs">
                                                      {runtimeStatus.tool_paths?.[toolName] ?? 'installed'}
                                                  </div>
                                              </div>
                                          ))
                                    : null}
                                {!runtimeStatus?.tools ? (
                                    <div className="text-muted-foreground text-sm">
                                        {isLoadingStatus ? 'Checking runtime tools...' : 'Runtime status unavailable.'}
                                    </div>
                                ) : null}
                            </div>
                        </div>

                        <div className="space-y-2">
                            <div className="text-sm font-medium">Missing Tools</div>
                            <div className="space-y-2">
                                {runtimeStatus?.missing?.length ? (
                                    runtimeStatus.missing.map((toolName) => (
                                        <div
                                            className="rounded-md border border-red-500/40 bg-red-500/10 px-3 py-2 text-sm text-red-200"
                                            key={toolName}
                                        >
                                            {toolName}
                                        </div>
                                    ))
                                ) : (
                                    <div className="border-border rounded-md border px-3 py-2 text-sm">
                                        {isLoadingStatus ? 'Checking runtime tools...' : 'No missing tools detected.'}
                                    </div>
                                )}
                            </div>
                        </div>
                    </div>

                    <div className="grid gap-4 md:grid-cols-2">
                        <div className="space-y-2">
                            <div className="text-sm font-medium">Nuclei Templates</div>
                            <div className="bg-background border-border rounded-md border px-3 py-2 text-sm">
                                {runtimeStatus?.nuclei_templates ?? 'missing'}
                            </div>
                        </div>
                        <div className="space-y-2">
                            <div className="text-sm font-medium">Runtime Error</div>
                            <div className="bg-background border-border rounded-md border px-3 py-2 text-sm">
                                {runtimeStatus?.error ?? 'No runtime error detected.'}
                            </div>
                        </div>
                    </div>
                </div>
            </div>
        </div>
    );
}

export default SettingsProviders;
