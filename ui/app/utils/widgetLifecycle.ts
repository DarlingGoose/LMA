
import type { WidgetSource } from '~/types/widgets'

export type WidgetLifecycle =
    | 'idle'
    | 'configuring'
    | 'loading'
    | 'ready'
    | 'empty'
    | 'refreshing'
    | 'partial'
    | 'stale'
    | 'permission_denied'
    | 'error'
    | 'snapshot'

export interface WidgetLifecycleInput {
    sources: WidgetSource[]
    status: Record<string, string>
    data: Record<string, unknown>
    parametersReady: boolean
    refreshing?: boolean
    snapshot?: boolean
}

export interface WidgetLifecycleResult {
    state: WidgetLifecycle
    hasData: boolean
    renderContent: boolean
    failedSources: string[]
    pendingSources: string[]
}

export function isEmptyWidgetData(value: unknown): boolean {
    if (value === undefined || value === null) return true

    if (Array.isArray(value)) return value.length === 0

    if (typeof value === 'object') {
        const record = value as Record<string, unknown>

        if (
            Object.keys(record).length === 1 &&
            Array.isArray(record.items)
        ) {
            return record.items.length === 0
        }
    }

    return false
}

export function resolveWidgetLifecycle(
    input: WidgetLifecycleInput,
): WidgetLifecycleResult {
    const sources = input.sources.filter(source => !source.internal)

    const failedSources = sources
        .filter(source =>
            ['error', 'denied', 'permission_denied'].includes(
                input.status[source.id] || '',
            ),
        )
        .map(source => source.id)

    const pendingSources = sources
        .filter(source =>
            !input.status[source.id] ||
            input.status[source.id] === 'loading',
        )
        .map(source => source.id)

    const hasData = sources.some(source =>
        !['denied', 'permission_denied'].includes(
            input.status[source.id] || '',
        ) &&
        !isEmptyWidgetData(input.data[source.id]),
    )

    function result(
        state: WidgetLifecycle,
        renderContent: boolean,
    ): WidgetLifecycleResult {
        return {
            state,
            hasData,
            renderContent,
            failedSources,
            pendingSources,
        }
    }

    if (input.snapshot) return result('snapshot', true)

    if (!input.parametersReady) {
        return result('configuring', false)
    }

    if (!sources.length) return result('ready', true)

    const allDenied = sources.every(source =>
        ['denied', 'permission_denied'].includes(
            input.status[source.id] || '',
        ),
    )

    if (allDenied) return result('permission_denied', false)

    if (hasData) {
        if (failedSources.length) return result('partial', true)

        if (sources.some(source =>
            input.status[source.id] === 'stale',
        )) {
            return result('stale', true)
        }

        if (input.refreshing || pendingSources.length) {
            return result('refreshing', true)
        }

        return result('ready', true)
    }

    if (failedSources.length === sources.length) {
        return result('error', false)
    }

    if (sources.some(source =>
        input.status[source.id] === 'stale',
    )) {
        return result('stale', true)
    }

    if (pendingSources.length) {
        const started = sources.some(source =>
            Boolean(input.status[source.id]),
        )

        return result(started ? 'loading' : 'idle', true)
    }

    if (failedSources.length) return result('partial', true)

    if (sources.every(source =>
        input.status[source.id] === 'empty' ||
        (
            input.status[source.id] === 'ready' &&
            isEmptyWidgetData(input.data[source.id])
        ),
    )) {
        return result('empty', true)
    }

    return result('ready', true)
}

