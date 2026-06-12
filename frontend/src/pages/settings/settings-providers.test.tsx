import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import SettingsProviders from './settings-providers';

const apiGetMock = vi.fn();
const apiPostMock = vi.fn();
const toastErrorMock = vi.fn();
const toastSuccessMock = vi.fn();

vi.mock('@/lib/axios', () => ({
    api: {
        get: (...args: unknown[]) => apiGetMock(...args),
        post: (...args: unknown[]) => apiPostMock(...args),
    },
}));

vi.mock('sonner', () => ({
    toast: {
        error: (...args: unknown[]) => toastErrorMock(...args),
        success: (...args: unknown[]) => toastSuccessMock(...args),
    },
}));

describe('SettingsProviders', () => {
    beforeEach(() => {
        apiGetMock.mockReset();
        apiPostMock.mockReset();
        toastErrorMock.mockReset();
        toastSuccessMock.mockReset();
        localStorage.clear();
    });

    it('saves the NVIDIA NIM settings on the server and refreshes providers', async () => {
        apiGetMock.mockImplementation((path: string) => {
            if (path === '/providers/runtime-status') {
                return Promise.resolve({
                    data: {
                        data: {
                            container_image: 'onex-runtime:latest',
                            container_name: 'onex-runtime',
                            last_healthcheck_at: '2026-06-03T12:00:00Z',
                            missing: [],
                            nuclei_templates: '/root/nuclei-templates',
                            tool_paths: { httpx: '/root/go/bin/httpx' },
                            tools: { httpx: 'available' },
                        },
                    },
                });
            }

            return Promise.resolve({
                data: {
                    data: {
                        base_url: 'https://integrate.api.nvidia.com/v1',
                        configured: false,
                        default_model: 'nvidia/llama-3.3-nemotron-super-49b-v1.5',
                        fast_model: 'meta/llama-3.1-8b-instruct',
                        key_count: 0,
                        keys: [],
                        provider_status: 'not_configured',
                        reasoning_mode: 'high',
                    },
                },
            });
        });
        apiPostMock.mockResolvedValue({
            data: { key_count: 2, name: 'nvidia_nim', status: 'configured' },
            status: 'success',
        });
        const dispatchSpy = vi.spyOn(window, 'dispatchEvent');

        render(<SettingsProviders />);

        fireEvent.change(screen.getByLabelText(/primary nvidia api key/i), {
            target: { value: 'nvapi-live-1' },
        });
        fireEvent.change(screen.getByLabelText(/secondary nvidia api key/i), {
            target: { value: 'nvapi-live-2' },
        });
        fireEvent.click(screen.getByRole('button', { name: /save settings/i }));

        await waitFor(() => {
            expect(apiPostMock).toHaveBeenCalledWith('/providers/nvidia-api-key', {
                apiKeys: ['nvapi-live-1', 'nvapi-live-2'],
                baseUrl: 'https://integrate.api.nvidia.com/v1',
                fastModel: 'meta/llama-3.1-8b-instruct',
                reasoningModel: 'nvidia/llama-3.3-nemotron-super-49b-v1.5',
                testOnly: false,
            });
            expect(toastSuccessMock).toHaveBeenCalled();
        });

        expect(apiGetMock).toHaveBeenCalledWith('/providers/runtime-status');
        expect(screen.getByText(/onex runtime/i)).toBeInTheDocument();
        expect(dispatchSpy).toHaveBeenCalledWith(expect.objectContaining({ type: 'providers:refresh' }));
        dispatchSpy.mockRestore();
    });
});
