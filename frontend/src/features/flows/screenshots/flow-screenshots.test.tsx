import { useEffect } from 'react';

import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import { StatusType } from '@/graphql/types';

import FlowScreenshots from './flow-screenshots';

const liveBrowserMounts = vi.hoisted(() => ({
    count: 0,
}));

vi.mock('@/providers/flow-provider', () => ({
    useFlow: () => ({
        flowData: { screenshots: [] },
        flowId: '7',
        flowStatus: StatusType.Running,
    }),
}));

vi.mock('@/hooks/use-auto-scroll', () => ({
    useAutoScroll: () => ({
        containerRef: { current: null },
        endRef: { current: null },
        hasNewMessages: false,
        isScrolledToBottom: true,
        scrollToEnd: vi.fn(),
    }),
}));

vi.mock('./flow-screenshot', () => ({
    default: () => <div>screenshot</div>,
}));

vi.mock('./live-browser-view', () => ({
    LiveBrowserView: ({ isActive }: { isActive?: boolean }) => {
        useEffect(() => {
            liveBrowserMounts.count += 1;
        }, []);

        return <div>{isActive ? 'live-browser-active' : 'live-browser-inactive'}</div>;
    },
}));

describe('FlowScreenshots', () => {
    it('keeps the live browser mounted while switching internal tabs', () => {
        render(<FlowScreenshots isPaneActive />);

        expect(screen.getByText('live-browser-active')).toBeInTheDocument();
        expect(liveBrowserMounts.count).toBe(1);

        fireEvent.click(screen.getByRole('button', { name: 'Screenshots' }));
        expect(screen.getByText('live-browser-inactive')).toBeInTheDocument();

        fireEvent.click(screen.getByRole('button', { name: 'Live Browser' }));
        expect(screen.getByText('live-browser-active')).toBeInTheDocument();
        expect(liveBrowserMounts.count).toBe(1);
    });
});
