import { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react';

import type { Provider } from '@/models/provider';

import { api, isApiSuccess } from '@/lib/axios';
import { makeNvidiaModelProviderName, NVIDIA_PROVIDER_NAME, parseNvidiaModelProviderName } from '@/lib/nvidia';
import { findProviderByName, sortProviders } from '@/models/provider';

const SELECTED_PROVIDER_KEY = 'selectedProvider';

interface ProvidersResponseItem {
    default_model: string;
    models: Array<{ name: string }>;
    name: string;
    type: string;
}

function isDisplayableNvidiaModel(modelName: string) {
    const lowerName = modelName.trim().toLowerCase();
    if (!lowerName) {
        return false;
    }

    const blockedFragments = [
        'embed',
        'bge-',
        'bge_',
        'rerank',
        'guard',
        'safety',
        'reward',
        'vision',
        'video',
        '-vl',
        'gliner',
        'nvclip',
        'neva',
        'cosmos',
        'vila',
        'translate',
        'deplot',
        'pii',
    ];

    return !blockedFragments.some((fragment) => lowerName.includes(fragment));
}

function expandProviderEntries(provider: ProvidersResponseItem): Provider[] {
    if (provider.type !== NVIDIA_PROVIDER_NAME || provider.models.length === 0) {
        return [
            {
                defaultModel: provider.default_model,
                models: provider.models,
                name: provider.name,
                type: provider.type,
            },
        ];
    }

    return provider.models
        .filter((model) => isDisplayableNvidiaModel(model.name))
        .map((model) => ({
            baseName: provider.name,
            defaultModel: provider.default_model,
            modelName: model.name,
            models: provider.models,
            name: makeNvidiaModelProviderName(model.name),
            type: provider.type,
        }));
}

function findDefaultNvidiaProvider(providers: Provider[]) {
    return (
        providers.find((provider) => {
            if (provider.type !== NVIDIA_PROVIDER_NAME || !provider.defaultModel) {
                return false;
            }

            return provider.modelName === provider.defaultModel;
        }) ?? null
    );
}

interface ProvidersContextValue {
    providers: Provider[];
    selectedProvider: null | Provider;
    setSelectedProvider: (provider: Provider) => void;
}

const ProvidersContext = createContext<ProvidersContextValue | undefined>(undefined);

interface ProvidersProviderProps {
    children: React.ReactNode;
}

export function ProvidersProvider({ children }: ProvidersProviderProps) {
    const [providers, setProviders] = useState<Provider[]>([]);
    const [isRetryingProviders, setIsRetryingProviders] = useState(false);
    const [hasExplicitSelection, setHasExplicitSelection] = useState(false);
    const [selectedProviderName, setSelectedProviderName] = useState<null | string>(() => {
        return localStorage.getItem(SELECTED_PROVIDER_KEY);
    });

    const loadProviders = useCallback(async () => {
        const handleUnavailableProviders = () => {
            setIsRetryingProviders(true);
            setProviders([]);
        };

        try {
            const response = await api.get<ProvidersResponseItem[]>('/providers/');
            if (!isApiSuccess(response) || !response.data) {
                handleUnavailableProviders();
                return;
            }

            const nextProviders = sortProviders(response.data.flatMap((provider) => expandProviderEntries(provider)));

            if (nextProviders.length === 0) {
                handleUnavailableProviders();
                return;
            }

            setIsRetryingProviders(false);
            setProviders(nextProviders);
        } catch {
            handleUnavailableProviders();
        }
    }, []);

    useEffect(() => {
        void loadProviders();
    }, [loadProviders]);

    useEffect(() => {
        const handleProvidersRefresh = () => {
            void loadProviders();
        };

        window.addEventListener('providers:refresh', handleProvidersRefresh);

        return () => {
            window.removeEventListener('providers:refresh', handleProvidersRefresh);
        };
    }, [loadProviders]);

    useEffect(() => {
        if (!isRetryingProviders) {
            return;
        }

        const refreshProviders = () => {
            void loadProviders();
        };
        const handleVisibilityChange = () => {
            if (document.visibilityState === 'visible') {
                refreshProviders();
            }
        };

        const intervalId = window.setInterval(refreshProviders, 5_000);
        window.addEventListener('focus', refreshProviders);
        document.addEventListener('visibilitychange', handleVisibilityChange);

        return () => {
            window.clearInterval(intervalId);
            window.removeEventListener('focus', refreshProviders);
            document.removeEventListener('visibilitychange', handleVisibilityChange);
        };
    }, [isRetryingProviders, loadProviders]);

    const selectedProvider = useMemo(() => {
        if (providers.length === 0) {
            return null;
        }

        const defaultNvidiaProvider = findDefaultNvidiaProvider(providers);

        if (selectedProviderName) {
            const savedProvider = findProviderByName(selectedProviderName, providers);

            if (savedProvider) {
                if (savedProvider.type === NVIDIA_PROVIDER_NAME && defaultNvidiaProvider && !hasExplicitSelection) {
                    const savedModelName =
                        savedProvider.modelName ?? parseNvidiaModelProviderName(savedProvider.name)?.modelName;

                    if (savedModelName !== defaultNvidiaProvider.modelName) {
                        return defaultNvidiaProvider;
                    }
                }

                return savedProvider;
            }
        }

        if (defaultNvidiaProvider) {
            return defaultNvidiaProvider;
        }

        return providers[0] ?? null;
    }, [hasExplicitSelection, providers, selectedProviderName]);

    useEffect(() => {
        if (!selectedProvider) {
            localStorage.removeItem(SELECTED_PROVIDER_KEY);
            return;
        }

        localStorage.setItem(SELECTED_PROVIDER_KEY, selectedProvider.name);
        if (selectedProvider.name !== selectedProviderName) {
            setSelectedProviderName(selectedProvider.name);
        }
    }, [selectedProvider, selectedProviderName]);

    const setSelectedProvider = (provider: Provider) => {
        setHasExplicitSelection(true);
        setSelectedProviderName(provider.name);
    };

    const value = {
        providers,
        selectedProvider,
        setSelectedProvider,
    };

    return <ProvidersContext.Provider value={value}>{children}</ProvidersContext.Provider>;
}

export function useProviders() {
    const context = useContext(ProvidersContext);

    if (context === undefined) {
        throw new Error('useProviders must be used within a ProvidersProvider');
    }

    return context;
}
