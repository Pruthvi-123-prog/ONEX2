import { zodResolver } from '@hookform/resolvers/zod';
import debounce from 'lodash/debounce';
import { Camera, ChevronDown, Monitor, Search, X } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';

import { Button } from '@/components/ui/button';
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty';
import { Form, FormControl, FormField } from '@/components/ui/form';
import { StatusType } from '@/graphql/types';
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from '@/components/ui/input-group';
import { cn } from '@/lib/utils';
import { useAutoScroll } from '@/hooks/use-auto-scroll';
import { useFlow } from '@/providers/flow-provider';

import FlowScreenshot from './flow-screenshot';
import { LiveBrowserView } from './live-browser-view';

const searchFormSchema = z.object({
    search: z.string(),
});

type ActiveTab = 'gallery' | 'live';

interface FlowScreenshotsProps {
    isPaneActive?: boolean;
}

function FlowScreenshots({ isPaneActive = true }: FlowScreenshotsProps) {
    const { flowData, flowId, flowStatus } = useFlow();
    const [activeTab, setActiveTab] = useState<ActiveTab>('live');

    const screenshots = useMemo(() => flowData?.screenshots ?? [], [flowData?.screenshots]);
    const [debouncedSearchValue, setDebouncedSearchValue] = useState('');

    const { containerRef, endRef, hasNewMessages, isScrolledToBottom, scrollToEnd } = useAutoScroll(
        screenshots,
        flowId,
    );

    const form = useForm<z.infer<typeof searchFormSchema>>({
        defaultValues: {
            search: '',
        },
        resolver: zodResolver(searchFormSchema),
    });

    const searchValue = form.watch('search');

    const debouncedUpdateSearch = useMemo(
        () =>
            debounce((value: string) => {
                setDebouncedSearchValue(value);
            }, 500),
        [],
    );

    useEffect(() => {
        debouncedUpdateSearch(searchValue);

        return () => {
            debouncedUpdateSearch.cancel();
        };
    }, [searchValue, debouncedUpdateSearch]);

    useEffect(() => {
        return () => {
            debouncedUpdateSearch.cancel();
        };
    }, [debouncedUpdateSearch]);

    useEffect(() => {
        form.reset({ search: '' });
        setDebouncedSearchValue('');
        debouncedUpdateSearch.cancel();
    }, [flowId, form, debouncedUpdateSearch]);

    const filteredScreenshots = useMemo(() => {
        const search = debouncedSearchValue.toLowerCase().trim();

        if (!search || !screenshots) {
            return screenshots || [];
        }

        return screenshots.filter((screenshot) => screenshot.url.toLowerCase().includes(search));
    }, [screenshots, debouncedSearchValue]);

    const hasScreenshots = filteredScreenshots && filteredScreenshots.length > 0;

    const isFlowActive = flowStatus ? ![StatusType.Failed, StatusType.Finished].includes(flowStatus) : true;

    return (
        <div className="flex h-full flex-col">
            <div className="bg-background sticky top-0 z-10 flex shrink-0 gap-1 border-b px-1 pt-1">
                <button
                    className={cn(
                        'flex items-center gap-1.5 rounded-t-md px-3 py-1.5 text-xs font-medium transition-colors',
                        activeTab === 'live'
                            ? 'bg-muted text-foreground border-primary border-b-2'
                            : 'text-muted-foreground hover:text-foreground',
                    )}
                    onClick={() => setActiveTab('live')}
                    type="button"
                >
                    <Monitor className="size-3.5" />
                    Live Browser
                    {isFlowActive && (
                        <span className="ml-0.5 inline-block size-1.5 animate-pulse rounded-full bg-green-500" />
                    )}
                </button>
                <button
                    className={cn(
                        'flex items-center gap-1.5 rounded-t-md px-3 py-1.5 text-xs font-medium transition-colors',
                        activeTab === 'gallery'
                            ? 'bg-muted text-foreground border-primary border-b-2'
                            : 'text-muted-foreground hover:text-foreground',
                    )}
                    onClick={() => setActiveTab('gallery')}
                    type="button"
                >
                    <Camera className="size-3.5" />
                    Screenshots
                    {screenshots.length > 0 && (
                        <span className="bg-muted-foreground/20 text-muted-foreground rounded-full px-1.5 py-px text-[10px]">
                            {screenshots.length}
                        </span>
                    )}
                </button>
            </div>

            <div className={cn('min-h-0 flex-1 overflow-hidden', activeTab !== 'live' && 'hidden')}>
                <LiveBrowserView
                    flowId={flowId}
                    isActive={isFlowActive && isPaneActive && activeTab === 'live'}
                />
            </div>

            <div className={cn('flex min-h-0 flex-1 flex-col overflow-hidden', activeTab !== 'gallery' && 'hidden')}>
                <div className="bg-background sticky top-0 z-10 px-1 pt-3 pb-4">
                    <Form {...form}>
                        <div className="p-px">
                            <FormField
                                control={form.control}
                                name="search"
                                render={({ field }) => (
                                    <FormControl>
                                        <InputGroup>
                                            <InputGroupAddon>
                                                <Search />
                                            </InputGroupAddon>
                                            <InputGroupInput
                                                {...field}
                                                autoComplete="off"
                                                placeholder="Search screenshots..."
                                                type="text"
                                            />
                                            {field.value && (
                                                <InputGroupAddon align="inline-end">
                                                    <InputGroupButton
                                                        onClick={() => {
                                                            form.reset({ search: '' });
                                                            setDebouncedSearchValue('');
                                                            debouncedUpdateSearch.cancel();
                                                        }}
                                                        type="button"
                                                    >
                                                        <X />
                                                    </InputGroupButton>
                                                </InputGroupAddon>
                                            )}
                                        </InputGroup>
                                    </FormControl>
                                )}
                            />
                        </div>
                    </Form>
                </div>

                {hasScreenshots ? (
                    <div className="relative flex-1 overflow-y-hidden">
                        <div
                            className="flex h-full flex-col gap-4 overflow-y-auto px-1"
                            ref={containerRef}
                        >
                            {filteredScreenshots.map((screenshot) => (
                                <FlowScreenshot
                                    key={screenshot.id}
                                    screenshot={screenshot}
                                />
                            ))}
                            <div ref={endRef} />
                        </div>

                        {!isScrolledToBottom && (
                            <Button
                                className="absolute right-4 bottom-4 z-10 shadow-md hover:shadow-lg"
                                onClick={() => scrollToEnd()}
                                size="icon-sm"
                                type="button"
                                variant="outline"
                            >
                                <ChevronDown />
                                {hasNewMessages && (
                                    <span className="bg-primary absolute -top-1.5 -right-1.5 size-3 rounded-full" />
                                )}
                            </Button>
                        )}
                    </div>
                ) : (
                    <Empty>
                        <EmptyHeader>
                            <EmptyMedia variant="icon">
                                <Camera />
                            </EmptyMedia>
                            <EmptyTitle>No screenshots available</EmptyTitle>
                            <EmptyDescription>
                                Screenshots will appear here once the agent captures them
                            </EmptyDescription>
                        </EmptyHeader>
                    </Empty>
                )}
            </div>
        </div>
    );
}

export default FlowScreenshots;
