import { useEffect } from 'react';

import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import FlowTabs from './flow-tabs';

const screenshotMounts = vi.hoisted(() => ({
    count: 0,
}));

vi.mock('@/hooks/use-breakpoint', () => ({
    useBreakpoint: () => ({ isDesktop: true }),
}));

vi.mock('@/features/flows/agents/flow-agents', () => ({ default: () => <div>agents</div> }));
vi.mock('@/features/flows/dashboard/flow-dashboard', () => ({ default: () => <div>dashboard</div> }));
vi.mock('@/features/flows/files/flow-files', () => ({ default: () => <div>files</div> }));
vi.mock('@/features/flows/messages/flow-assistant-messages', () => ({ default: () => <div>assistant</div> }));
vi.mock('@/features/flows/messages/flow-automation-messages', () => ({ default: () => <div>automation</div> }));
vi.mock('@/features/flows/tasks/flow-tasks', () => ({ default: () => <div>tasks</div> }));
vi.mock('@/features/flows/terminal/flow-terminal', () => ({ default: () => <div>terminal</div> }));
vi.mock('@/features/flows/tools/flow-tools', () => ({ default: () => <div>tools</div> }));
vi.mock('@/features/flows/vector-stores/flow-vector-stores', () => ({ default: () => <div>memory</div> }));
vi.mock('@/features/flows/screenshots/flow-screenshots', () => ({
    default: ({ isPaneActive }: { isPaneActive?: boolean }) => {
        useEffect(() => {
            screenshotMounts.count += 1;
        }, []);

        return <div>{isPaneActive ? 'screenshots-active' : 'screenshots-inactive'}</div>;
    },
}));

describe('FlowTabs', () => {
    it('keeps the screenshots pane mounted while inactive', () => {
        const { rerender } = render(
            <FlowTabs
                activeTab="terminal"
                onTabChange={() => {}}
            />,
        );

        expect(screen.getByText('screenshots-inactive')).toBeInTheDocument();
        expect(screenshotMounts.count).toBe(1);

        rerender(
            <FlowTabs
                activeTab="screenshots"
                onTabChange={() => {}}
            />,
        );

        expect(screen.getByText('screenshots-active')).toBeInTheDocument();
        expect(screenshotMounts.count).toBe(1);
    });
});
