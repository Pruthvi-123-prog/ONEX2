import { render, waitFor } from '@testing-library/react';
import { createMemoryRouter, Outlet, RouterProvider } from 'react-router-dom';
import { describe, expect, it } from 'vitest';

import { apolloTitle } from '@/lib/route-titles/apollo-title';

import { DocumentTitle } from './document-title';

const renderAt = (initialPath: string, routes: Parameters<typeof createMemoryRouter>[0]) => {
    const router = createMemoryRouter(routes, { initialEntries: [initialPath] });

    return render(<RouterProvider router={router} />);
};

describe('DocumentTitle', () => {
    it('renders APP_NAME when no matched route exposes a title handle', async () => {
        renderAt('/anywhere', [
            {
                children: [{ element: <span>page</span>, path: 'anywhere' }],
                element: (
                    <>
                        <DocumentTitle />
                        <Outlet />
                    </>
                ),
                path: '/',
            },
        ]);

        await waitFor(() => expect(document.title).toBe('ONEX'));
    });

    it('renders a static title from handle', async () => {
        renderAt('/dashboard', [
            {
                children: [{ element: <span>page</span>, handle: { title: 'Dashboard' }, path: 'dashboard' }],
                element: (
                    <>
                        <DocumentTitle />
                        <Outlet />
                    </>
                ),
                path: '/',
            },
        ]);

        await waitFor(() => expect(document.title).toBe('Dashboard — ONEX'));
    });

    it('renders a derived title from a handle.title function reading params', async () => {
        renderAt('/prompts/agentSelector', [
            {
                children: [
                    {
                        element: <span>page</span>,
                        handle: {
                            title: ({ promptId }: Record<string, string | undefined>) =>
                                promptId
                                    ? promptId.replaceAll(/([A-Z])/g, ' $1').replace(/^./, (s) => s.toUpperCase())
                                    : 'Prompt',
                        },
                        path: 'prompts/:promptId',
                    },
                ],
                element: (
                    <>
                        <DocumentTitle />
                        <Outlet />
                    </>
                ),
                path: '/',
            },
        ]);

        await waitFor(() => expect(document.title).toBe('Agent Selector — ONEX'));
    });

    it('renders the deepest matching handle (child wins over parent)', async () => {
        renderAt('/settings/api-tokens', [
            {
                children: [
                    {
                        children: [
                            { element: <span>tokens</span>, handle: { title: 'API tokens' }, path: 'api-tokens' },
                        ],
                        element: <Outlet />,
                        handle: { title: 'Settings' },
                        path: 'settings',
                    },
                ],
                element: (
                    <>
                        <DocumentTitle />
                        <Outlet />
                    </>
                ),
                path: '/',
            },
        ]);

        await waitFor(() => expect(document.title).toBe('API tokens — ONEX'));
    });

    it('renders a title component produced by apolloTitle()', async () => {
        const CustomTitle = apolloTitle<{ name: string }, Record<string, never>>({
            select: (data, { id }) => `Custom #${id} ${data?.name ?? ''}`.trim(),
            useQuery: (() => ({ data: { name: 'thing' } })) as never,
            variables: () => ({}),
        });

        renderAt('/items/42', [
            {
                children: [{ element: <span>page</span>, handle: { title: CustomTitle }, path: 'items/:id' }],
                element: (
                    <>
                        <DocumentTitle />
                        <Outlet />
                    </>
                ),
                path: '/',
            },
        ]);

        await waitFor(() => expect(document.title).toBe('Custom #42 thing — ONEX'));
    });

    it('treats an unmarked function as a plain resolver, not a component', async () => {
        const resolveTitle = (params: Record<string, string | undefined>) => `Item ${params.id}`;

        renderAt('/items/7', [
            {
                children: [{ element: <span>page</span>, handle: { title: resolveTitle }, path: 'items/:id' }],
                element: (
                    <>
                        <DocumentTitle />
                        <Outlet />
                    </>
                ),
                path: '/',
            },
        ]);

        await waitFor(() => expect(document.title).toBe('Item 7 — ONEX'));
    });

    it('falls back to APP_NAME when handle.title returns an empty string', async () => {
        renderAt('/x', [
            {
                children: [{ element: <span>page</span>, handle: { title: '' }, path: 'x' }],
                element: (
                    <>
                        <DocumentTitle />
                        <Outlet />
                    </>
                ),
                path: '/',
            },
        ]);

        await waitFor(() => expect(document.title).toBe('ONEX'));
    });
});
