import { formatNvidiaModelName, parseNvidiaModelProviderName, NVIDIA_PROVIDER_NAME } from '@/lib/nvidia';

export interface ProviderModel {
    name: string;
}

export interface Provider {
    baseName?: string;
    defaultModel?: string;
    modelName?: string;
    models?: ProviderModel[];
    name: string;
    type: string;
}

/**
 * Generates a display name for a provider
 * If the name matches the type, only the name is returned
 * Otherwise, returns "name - type"
 */
export const getProviderDisplayName = (provider: Provider): string => {
    if (provider.type === NVIDIA_PROVIDER_NAME) {
        const modelName = provider.modelName ?? parseNvidiaModelProviderName(provider.name)?.modelName;
        if (modelName) {
            return formatNvidiaModelName(modelName);
        }

        return 'NVIDIA NIM';
    }

    return provider.name;
};

/**
 * Checks if a provider exists in the list of providers
 */
export const isProviderValid = (provider: Provider, providers: Provider[]): boolean => {
    return providers.some((p) => p.name === provider.name && p.type === provider.type);
};

/**
 * Finds a provider by name and type
 */
export const findProvider = (provider: Provider, providers: Provider[]): Provider | undefined => {
    return providers.find((p) => p.name === provider.name && p.type === provider.type);
};

/**
 * Finds a provider by name
 */
export const findProviderByName = (providerName: string, providers: Provider[]): Provider | undefined => {
    return providers.find((provider) => provider.name === providerName);
};

/**
 * Sorts providers by name alphabetically
 */
export const sortProviders = (providers: Provider[]): Provider[] => {
    return [...providers].sort((a, b) => {
        const typeCompare = a.type.localeCompare(b.type);
        if (typeCompare !== 0) {
            return typeCompare;
        }

        return getProviderDisplayName(a).localeCompare(getProviderDisplayName(b));
    });
};
