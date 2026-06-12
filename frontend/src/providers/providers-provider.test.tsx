import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { NVIDIA_PROVIDER_NAME } from '@/lib/nvidia';

import { ProvidersProvider, useProviders } from './providers-provider';

const apiGetMock = vi.fn();
const SELECTED_PROVIDER_KEY = 'selectedProvider';

vi.mock('@/lib/axios', () => ({
    api: {
        get: (...args: unknown[]) => apiGetMock(...args),
    },
    isApiSuccess: (response: { status: string }) => response.status === 'success',
}));

function Consumer() {
    const { providers, selectedProvider, setSelectedProvider } = useProviders();

    return (
        <div>
            <div data-testid="providers">{providers.map((provider) => provider.name).join(',')}</div>
            <div data-testid="selected">{selectedProvider?.name ?? 'none'}</div>
            {providers.map((provider) => (
                <button
                    key={provider.name}
                    onClick={() => setSelectedProvider(provider)}
                    type="button"
                >
                    {provider.name}
                </button>
            ))}
        </div>
    );
}

describe('ProvidersProvider', () => {
    beforeEach(() => {
        apiGetMock.mockReset();
        localStorage.clear();
    });

    it('loads the NVIDIA provider from the backend and selects it by default', async () => {
        apiGetMock.mockResolvedValue({
            data: [
                {
                    default_model: 'nvidia/nemotron-3-super',
                    models: [{ name: 'nvidia/nemotron-3-super' }, { name: 'nvidia/nemotron-3-nano' }],
                    name: NVIDIA_PROVIDER_NAME,
                    type: NVIDIA_PROVIDER_NAME,
                },
            ],
            status: 'success',
        });

        render(
            <ProvidersProvider>
                <Consumer />
            </ProvidersProvider>,
        );

        await waitFor(() => {
            expect(screen.getByTestId('providers')).toHaveTextContent(
                'nvidia_nim::nvidia/nemotron-3-nano,nvidia_nim::nvidia/nemotron-3-super',
            );
            expect(screen.getByTestId('selected')).toHaveTextContent('nvidia_nim::nvidia/nemotron-3-super');
        });
    });

    it('ignores stale NVIDIA model selections and reverts to the backend default model', async () => {
        localStorage.setItem(SELECTED_PROVIDER_KEY, 'nvidia_nim::baai/bge-m3');
        apiGetMock.mockResolvedValue({
            data: [
                {
                    default_model: 'nvidia/nemotron-3-super',
                    models: [
                        { name: 'baai/bge-m3' },
                        { name: 'nvidia/nemotron-3-super' },
                        { name: 'meta/llama-3.1-70b-instruct' },
                    ],
                    name: NVIDIA_PROVIDER_NAME,
                    type: NVIDIA_PROVIDER_NAME,
                },
            ],
            status: 'success',
        });

        render(
            <ProvidersProvider>
                <Consumer />
            </ProvidersProvider>,
        );

        await waitFor(() => {
            expect(screen.getByTestId('providers')).toHaveTextContent(
                'nvidia_nim::meta/llama-3.1-70b-instruct,nvidia_nim::nvidia/nemotron-3-super',
            );
            expect(screen.getByTestId('providers')).not.toHaveTextContent('baai/bge-m3');
            expect(screen.getByTestId('selected')).toHaveTextContent('nvidia_nim::nvidia/nemotron-3-super');
        });
    });

    it('keeps an explicit NVIDIA model selection after the user changes it in the dropdown', async () => {
        apiGetMock.mockResolvedValue({
            data: [
                {
                    default_model: 'nvidia/nemotron-3-super',
                    models: [{ name: 'nvidia/nemotron-3-super' }, { name: 'meta/llama-3.1-70b-instruct' }],
                    name: NVIDIA_PROVIDER_NAME,
                    type: NVIDIA_PROVIDER_NAME,
                },
            ],
            status: 'success',
        });

        render(
            <ProvidersProvider>
                <Consumer />
            </ProvidersProvider>,
        );

        await waitFor(() => {
            expect(screen.getByTestId('selected')).toHaveTextContent('nvidia_nim::nvidia/nemotron-3-super');
        });

        fireEvent.click(screen.getByRole('button', { name: 'nvidia_nim::meta/llama-3.1-70b-instruct' }));

        await waitFor(() => {
            expect(screen.getByTestId('selected')).toHaveTextContent('nvidia_nim::meta/llama-3.1-70b-instruct');
        });
    });

    it('clears the provider list when the backend list is unavailable', async () => {
        apiGetMock.mockResolvedValue({
            data: [],
            status: 'success',
        });

        render(
            <ProvidersProvider>
                <Consumer />
            </ProvidersProvider>,
        );

        await waitFor(() => {
            expect(screen.getByTestId('providers')).toHaveTextContent('');
            expect(screen.getByTestId('selected')).toHaveTextContent('none');
        });
    });

    it('retries the provider list when the backend becomes available again', async () => {
        apiGetMock
            .mockResolvedValueOnce({
                data: [],
                status: 'success',
            })
            .mockResolvedValueOnce({
                data: [
                    {
                        default_model: 'nvidia/nemotron-3-super',
                        models: [{ name: 'nvidia/nemotron-3-super' }, { name: 'nvidia/nemotron-nano-3-30b-a3b' }],
                        name: NVIDIA_PROVIDER_NAME,
                        type: NVIDIA_PROVIDER_NAME,
                    },
                ],
                status: 'success',
            });

        render(
            <ProvidersProvider>
                <Consumer />
            </ProvidersProvider>,
        );

        await waitFor(() => {
            expect(screen.getByTestId('providers')).toHaveTextContent('');
        });

        window.dispatchEvent(new Event('providers:refresh'));

        await waitFor(() => {
            expect(screen.getByTestId('providers')).toHaveTextContent(
                'nvidia_nim::nvidia/nemotron-3-super,nvidia_nim::nvidia/nemotron-nano-3-30b-a3b',
            );
        });
    });
});
