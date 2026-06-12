export const NVIDIA_API_KEY_STORAGE_KEY = 'onex.nvidia_api_key';
export const NVIDIA_PROVIDER_NAME = 'nvidia_nim';
export const NVIDIA_MODEL_PROVIDER_SEPARATOR = '::';

export function makeNvidiaModelProviderName(modelName: string) {
    const trimmedModelName = modelName.trim();

    if (!trimmedModelName) {
        return NVIDIA_PROVIDER_NAME;
    }

    return `${NVIDIA_PROVIDER_NAME}${NVIDIA_MODEL_PROVIDER_SEPARATOR}${trimmedModelName}`;
}

export function parseNvidiaModelProviderName(providerName: string) {
    if (providerName === NVIDIA_PROVIDER_NAME) {
        return {
            baseName: NVIDIA_PROVIDER_NAME,
            modelName: null,
        };
    }

    const prefix = `${NVIDIA_PROVIDER_NAME}${NVIDIA_MODEL_PROVIDER_SEPARATOR}`;
    if (!providerName.startsWith(prefix)) {
        return null;
    }

    const modelName = providerName.slice(prefix.length).trim();
    if (!modelName) {
        return null;
    }

    return {
        baseName: NVIDIA_PROVIDER_NAME,
        modelName,
    };
}

export function formatNvidiaModelName(modelName: string) {
    const trimmedModelName = modelName.trim();
    if (!trimmedModelName) {
        return 'NVIDIA NIM';
    }

    const withoutVendorPrefix = trimmedModelName.includes('/')
        ? (trimmedModelName.split('/').at(-1) ?? trimmedModelName)
        : trimmedModelName;

    return withoutVendorPrefix.replace(/[-_]+/g, ' ').replace(/\b\w/g, (char) => char.toUpperCase());
}
