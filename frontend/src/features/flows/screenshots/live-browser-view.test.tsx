import { MockedProvider } from '@apollo/client/testing/react';
import { render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import LiveBrowserView from './live-browser-view';

const okResponse = <T,>(data: T) =>
    Promise.resolve({
        json: async () => ({ data, status: 'success' }),
        ok: true,
    });

describe('LiveBrowserView', () => {
    afterEach(() => {
        vi.unstubAllGlobals();
    });

    it('bootstraps the browser session automatically on first mount', async () => {
        const fetchMock = vi
            .fn()
            .mockImplementationOnce(() =>
                okResponse({
                    bootstrapped: true,
                    connected: true,
                    eligible: true,
                    success: true,
                    title: 'Target',
                    url: 'https://testasp.vulnweb.com',
                }),
            )
            .mockImplementationOnce(() =>
                okResponse({
                    bootstrapped: true,
                    connected: true,
                    eligible: true,
                    screenshot: 'ZmFrZQ==',
                    success: true,
                    title: 'Target',
                    url: 'https://testasp.vulnweb.com',
                }),
            );

        vi.stubGlobal('fetch', fetchMock);

        render(
            <MockedProvider>
                <LiveBrowserView
                    flowId="9"
                    isActive={false}
                />
            </MockedProvider>,
        );

        await waitFor(() => {
            expect(fetchMock).toHaveBeenCalledTimes(2);
        });

        expect(fetchMock.mock.calls[0]?.[0]).toBe('/api/v1/flows/9/browser/session');
        expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({
            credentials: 'include',
            method: 'POST',
        });
        expect(fetchMock.mock.calls[1]?.[0]).toBe('/api/v1/flows/9/browser/screenshot');
        expect(screen.getByText('https://testasp.vulnweb.com')).toBeInTheDocument();
    });
});
