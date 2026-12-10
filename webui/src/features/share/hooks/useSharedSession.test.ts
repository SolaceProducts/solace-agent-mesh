// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { createElement } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

import type { SharedArtifact, SharedSessionView } from "@/types/share";

function createWrapper() {
    const queryClient = new QueryClient({
        defaultOptions: {
            queries: { retry: false },
            mutations: { retry: false },
        },
    });
    return function Wrapper({ children }: { children: React.ReactNode }) {
        return createElement(QueryClientProvider, { client: queryClient }, children);
    };
}

let mockNavigate: ReturnType<typeof vi.fn>;
let mockShareId: string;
let mockSearch: string;
let mockViewArgs: unknown[];
let mockSessionQueryReturn: Record<string, unknown>;
let mockForkMutateAsync: ReturnType<typeof vi.fn>;
let mockForkMutationReturn: Record<string, unknown>;
let mockDownloadSharedArtifact: ReturnType<typeof vi.fn>;

function buildSessionView(overrides?: Partial<SharedSessionView>): SharedSessionView {
    return {
        id: "share-abc",
        title: "Test Session",
        ownerEmail: "owner@example.com",
        createdAt: new Date(1700000000000).toISOString(),
        accessType: "public",
        generalAccess: "invited",
        tasks: [],
        artifacts: [],
        ...overrides,
    };
}

function buildArtifact(overrides?: Partial<SharedArtifact>): SharedArtifact {
    return {
        filename: "report.pdf",
        mimeType: "application/pdf",
        size: 1024,
        lastModified: "2024-01-15T10:00:00Z",
        version: 1,
        versionCount: 1,
        description: "A report",
        source: "agent-1",
        ...overrides,
    };
}

describe("useSharedSession", () => {
    let useSharedSession: typeof import("./useSharedSession").useSharedSession;
    let formatDateYMD: typeof import("./useSharedSession").formatDateYMD;

    beforeEach(async () => {
        vi.resetModules();

        mockNavigate = vi.fn();
        mockShareId = "share-abc";
        mockSearch = "";
        mockViewArgs = [];
        mockForkMutateAsync = vi.fn();
        mockDownloadSharedArtifact = vi.fn().mockResolvedValue(new Blob(["content"]));

        mockSessionQueryReturn = {
            data: undefined,
            isLoading: false,
            error: null,
        };

        mockForkMutationReturn = {
            mutateAsync: mockForkMutateAsync,
            isPending: false,
        };

        vi.doMock("react-router-dom", () => ({
            useParams: () => ({ shareId: mockShareId }),
            useNavigate: () => mockNavigate,
            useSearchParams: () => [new URLSearchParams(mockSearch)],
        }));

        vi.doMock("@/api/share", () => ({
            useSharedSessionView: (...args: unknown[]) => {
                mockViewArgs = args;
                return mockSessionQueryReturn;
            },
            PREVIEW_INVITEE_PARAM: "viewer",
            useForkSharedChat: () => mockForkMutationReturn,
            downloadSharedArtifact: mockDownloadSharedArtifact,
            shareKeys: { sharedWithMeAll: () => ["shares", "shared-with-me"] },
        }));

        vi.doMock("./useShareRevokedSSE", () => ({ useShareRevokedSSE: vi.fn() }));

        vi.doMock("@/utils/download", () => ({
            downloadBlob: vi.fn(),
        }));

        const mod = await import("./useSharedSession");
        useSharedSession = mod.useSharedSession;
        formatDateYMD = mod.formatDateYMD;
    });

    describe("loading state", () => {
        test("returns loading=true when query is loading", () => {
            mockSessionQueryReturn = { data: undefined, isLoading: true, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.loading).toBe(true);
            expect(result.current.session).toBeNull();
            expect(result.current.error).toBeNull();
        });
    });

    describe("error state", () => {
        test("returns error message when query fails with Error instance", () => {
            mockSessionQueryReturn = {
                data: undefined,
                isLoading: false,
                error: new Error("Network timeout"),
            };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.error).toBe("Network timeout");
            expect(result.current.loading).toBe(false);
        });

        test("returns fallback error message for non-Error errors", () => {
            mockSessionQueryReturn = {
                data: undefined,
                isLoading: false,
                error: "some string error",
            };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.error).toBe("Failed to load shared session");
        });

        test.each([
            [403, true],
            [404, true],
            [500, false],
        ])("treats a %s from the view request as unavailable: %s", (status, want) => {
            mockSessionQueryReturn = {
                data: undefined,
                isLoading: false,
                error: Object.assign(new Error("view failed"), { status }),
            };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.isUnavailable).toBe(want);
        });

        test.each([
            [403, true],
            [404, true],
            [500, false],
        ])("a %s from the view request refreshes shared with me: %s", (status, want) => {
            mockSessionQueryReturn = { data: buildSessionView(), isLoading: false, error: Object.assign(new Error("view failed"), { status }) };
            const client = new QueryClient();
            const invalidate = vi.spyOn(client, "invalidateQueries");

            renderHook(() => useSharedSession(), { wrapper: ({ children }) => createElement(QueryClientProvider, { client }, children) });

            expect(invalidate.mock.calls).toEqual(want ? [[{ queryKey: ["shares", "shared-with-me"] }]] : []);
        });
    });

    describe("session data", () => {
        test("returns session data when loaded", () => {
            const session = buildSessionView({ title: "My Shared Chat" });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.session).toEqual(session);
            expect(result.current.shareId).toBe("share-abc");
            expect(result.current.loading).toBe(false);
            expect(result.current.error).toBeNull();
        });
    });

    describe("convertedArtifacts", () => {
        test("maps SharedArtifact[] to ArtifactInfo[]", () => {
            const artifacts: SharedArtifact[] = [buildArtifact({ filename: "file1.txt", mimeType: "text/plain", size: 100 }), buildArtifact({ filename: "file2.pdf", mimeType: "application/pdf", size: 2048, version: 3, versionCount: 5 })];
            const session = buildSessionView({ artifacts });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.convertedArtifacts).toHaveLength(2);
            expect(result.current.convertedArtifacts[0]).toMatchObject({
                filename: "file1.txt",
                mimeType: "text/plain",
                size: 100,
            });
            expect(result.current.convertedArtifacts[1]).toMatchObject({
                filename: "file2.pdf",
                mimeType: "application/pdf",
                size: 2048,
                version: 3,
                versionCount: 5,
            });
        });

        test("returns empty array when no artifacts", () => {
            const session = buildSessionView({ artifacts: [] });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.convertedArtifacts).toEqual([]);
        });
    });

    describe("messages", () => {
        test("carries artifact tags so a __working card stays hidden instead of showing as deleted", () => {
            const session = buildSessionView({
                tasks: [
                    {
                        id: "task-1",
                        sessionId: "session-1",
                        userId: "user-1",
                        createdAt: new Date(1700000000000).toISOString(),
                        messageBubbles: [
                            {
                                id: "msg-1",
                                type: "agent",
                                text: "Deck ready.",
                                parts: [{ kind: "artifact", name: "deck-spec.yaml", status: "completed", tags: ["__working"] }],
                            },
                        ] as unknown as import("@/types/storage").MessageBubble[],
                    },
                ],
            });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.messages[0].parts).toEqual([expect.objectContaining({ kind: "artifact", name: "deck-spec.yaml", tags: ["__working"] })]);
        });

        test("carries a returned file part's tags so a __working return stays hidden", () => {
            const session = buildSessionView({
                tasks: [
                    {
                        id: "task-1",
                        sessionId: "session-1",
                        userId: "user-1",
                        createdAt: new Date(1700000000000).toISOString(),
                        messageBubbles: [
                            {
                                id: "msg-1",
                                type: "agent",
                                text: "Deck ready.",
                                parts: [{ kind: "file", file: { name: "deck-spec.yaml", uri: "artifact://s/deck-spec.yaml" }, metadata: { tags: ["__working"] } }],
                            },
                        ] as unknown as import("@/types/storage").MessageBubble[],
                    },
                ],
            });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.messages[0].parts).toEqual([expect.objectContaining({ kind: "file", metadata: { tags: ["__working"] } })]);
        });

        test("parses task messageBubbles into MessageFE[] format", () => {
            const session = buildSessionView({
                tasks: [
                    {
                        id: "task-1",
                        sessionId: "session-1",
                        userId: "user-1",
                        createdAt: new Date(1700000000000).toISOString(),
                        messageBubbles: [
                            {
                                id: "msg-1",
                                type: "user",
                                text: "Hello",
                                parts: [{ kind: "text", text: "Hello" }],
                            },
                            {
                                id: "msg-2",
                                type: "agent",
                                text: "Hi there",
                                parts: [{ kind: "text", text: "Hi there" }],
                                senderDisplayName: "Bot",
                            },
                        ] as unknown as import("@/types/storage").MessageBubble[],
                    },
                ],
            });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.messages).toHaveLength(2);

            const userMsg = result.current.messages[0];
            expect(userMsg.isUser).toBe(true);
            expect(userMsg.role).toBe("user");
            expect(userMsg.taskId).toBe("task-1");
            expect(userMsg.parts).toEqual([{ kind: "text", text: "Hello" }]);

            const agentMsg = result.current.messages[1];
            expect(agentMsg.isUser).toBe(false);
            expect(agentMsg.role).toBe("agent");
            expect(agentMsg.senderDisplayName).toBe("Bot");
        });

        test("uses workflowTaskId when available", () => {
            const session = buildSessionView({
                tasks: [
                    {
                        id: "task-1",
                        workflowTaskId: "workflow-task-99",
                        sessionId: "session-1",
                        userId: "user-1",
                        createdAt: new Date(1700000000000).toISOString(),
                        messageBubbles: [
                            {
                                id: "msg-1",
                                type: "user",
                                parts: [{ kind: "text", text: "Test" }],
                            },
                        ] as unknown as import("@/types/storage").MessageBubble[],
                    },
                ],
            });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.messages[0].taskId).toBe("workflow-task-99");
        });

        test("handles string messageBubbles by parsing JSON", () => {
            const session = buildSessionView({
                tasks: [
                    {
                        id: "task-1",
                        sessionId: "session-1",
                        userId: "user-1",
                        createdAt: new Date(1700000000000).toISOString(),
                        messageBubbles: JSON.stringify([{ id: "msg-1", type: "user", parts: [{ kind: "text", text: "Parsed" }] }]) as unknown as import("@/types/storage").MessageBubble[],
                    },
                ],
            });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.messages).toHaveLength(1);
            expect(result.current.messages[0].parts).toEqual([{ kind: "text", text: "Parsed" }]);
        });

        test("falls back to bubble.text when parts is absent", () => {
            const session = buildSessionView({
                tasks: [
                    {
                        id: "task-1",
                        sessionId: "session-1",
                        userId: "user-1",
                        createdAt: new Date(1700000000000).toISOString(),
                        messageBubbles: [{ id: "msg-1", type: "agent", text: "Fallback text" }] as unknown as import("@/types/storage").MessageBubble[],
                    },
                ],
            });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.messages[0].parts).toEqual([{ kind: "text", text: "Fallback text" }]);
        });
    });

    describe("ragData", () => {
        test("extracts RAG data from task metadata", () => {
            const session = buildSessionView({
                tasks: [
                    {
                        id: "task-1",
                        sessionId: "session-1",
                        userId: "user-1",
                        createdAt: new Date(1700000000000).toISOString(),
                        messageBubbles: [],
                        taskMetadata: {
                            schemaVersion: 1,
                            ragData: [{ source: "doc1.pdf", content: "relevant content", score: 0.95 }],
                        },
                    },
                ],
            });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.ragData).toHaveLength(1);
            expect(result.current.ragData[0]).toMatchObject({ source: "doc1.pdf", content: "relevant content" });
        });

        test("returns empty array when no tasks have RAG data", () => {
            const session = buildSessionView({
                tasks: [
                    {
                        id: "task-1",
                        sessionId: "session-1",
                        userId: "user-1",
                        createdAt: new Date(1700000000000).toISOString(),
                        messageBubbles: [],
                        taskMetadata: null,
                    },
                ],
            });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.ragData).toEqual([]);
        });
    });

    describe("handleSharedArtifactDownload", () => {
        test("calls downloadSharedArtifact with shareId and filename", async () => {
            const session = buildSessionView();
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            await act(async () => {
                await result.current.handleSharedArtifactDownload({
                    filename: "report.pdf",
                    mimeType: "application/pdf",
                    size: 1024,
                    lastModified: "2024-01-01",
                });
            });

            expect(mockDownloadSharedArtifact).toHaveBeenCalledWith("share-abc", "report.pdf", null);
        });

        test("a preview of one invitee loads and downloads what that invitee sees", async () => {
            mockSearch = "viewer=invitee-1";
            mockSessionQueryReturn = { data: buildSessionView(), isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });
            await act(async () => {
                await result.current.handleSharedArtifactDownload({ filename: "report.pdf", mimeType: "application/pdf", size: 1024, lastModified: "2024-01-01" });
            });

            expect(mockViewArgs).toEqual(["share-abc", "invitee-1"]);
            expect(result.current.previewInviteeId).toBe("invitee-1");
            expect(mockDownloadSharedArtifact).toHaveBeenCalledWith("share-abc", "report.pdf", "invitee-1");
        });
    });

    describe("handleForkChat", () => {
        test("calls fork mutation and navigates to /chat", async () => {
            const session = buildSessionView();
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };
            mockForkMutateAsync.mockResolvedValue({ sessionId: "new-session-123" });

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            await act(async () => {
                await result.current.handleForkChat();
            });

            expect(mockForkMutateAsync).toHaveBeenCalledWith("share-abc");
            expect(mockNavigate).toHaveBeenCalledWith("/chat");
        });

        test("dispatches events after forking", async () => {
            vi.useFakeTimers();
            const session = buildSessionView();
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };
            mockForkMutateAsync.mockResolvedValue({ sessionId: "new-session-456" });

            const dispatchSpy = vi.spyOn(window, "dispatchEvent");

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            await act(async () => {
                await result.current.handleForkChat();
            });

            await act(async () => {
                vi.advanceTimersByTime(250);
            });

            const eventTypes = dispatchSpy.mock.calls.map(call => (call[0] as CustomEvent).type);
            expect(eventTypes).toContain("new-chat-session");
            expect(eventTypes).toContain("switch-to-session");

            const switchEvent = dispatchSpy.mock.calls.find(call => (call[0] as CustomEvent).type === "switch-to-session");
            expect((switchEvent![0] as CustomEvent).detail).toEqual({ sessionId: "new-session-456" });

            dispatchSpy.mockRestore();
            vi.useRealTimers();
        });

        test("does not fork when already forking", async () => {
            const session = buildSessionView();
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };
            mockForkMutationReturn = { mutateAsync: mockForkMutateAsync, isPending: true };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            await act(async () => {
                await result.current.handleForkChat();
            });

            expect(mockForkMutateAsync).not.toHaveBeenCalled();
        });
    });

    describe("lastMessageIndexByTaskId", () => {
        test("correctly maps task IDs to last message index", () => {
            const session = buildSessionView({
                tasks: [
                    {
                        id: "task-1",
                        sessionId: "session-1",
                        userId: "user-1",
                        createdAt: new Date(1700000000000).toISOString(),
                        messageBubbles: [
                            { id: "msg-1", type: "user", parts: [{ kind: "text", text: "Q1" }] },
                            { id: "msg-2", type: "agent", parts: [{ kind: "text", text: "A1" }] },
                        ] as unknown as import("@/types/storage").MessageBubble[],
                    },
                    {
                        id: "task-2",
                        sessionId: "session-1",
                        userId: "user-1",
                        createdAt: new Date(1700000001000).toISOString(),
                        messageBubbles: [
                            { id: "msg-3", type: "user", parts: [{ kind: "text", text: "Q2" }] },
                            { id: "msg-4", type: "agent", parts: [{ kind: "text", text: "A2" }] },
                        ] as unknown as import("@/types/storage").MessageBubble[],
                    },
                ],
            });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.lastMessageIndexByTaskId.get("task-1")).toBe(1);
            expect(result.current.lastMessageIndexByTaskId.get("task-2")).toBe(3);
        });
    });

    describe("hasRagSources", () => {
        test("is true when ragData is non-empty", () => {
            const session = buildSessionView({
                tasks: [
                    {
                        id: "task-1",
                        sessionId: "session-1",
                        userId: "user-1",
                        createdAt: new Date(1700000000000).toISOString(),
                        messageBubbles: [],
                        taskMetadata: {
                            schemaVersion: 1,
                            ragData: [{ source: "doc.pdf", content: "data" }],
                        },
                    },
                ],
            });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.hasRagSources).toBe(true);
        });

        test("is false when ragData is empty", () => {
            const session = buildSessionView({ tasks: [] });
            mockSessionQueryReturn = { data: session, isLoading: false, error: null };

            const { result } = renderHook(() => useSharedSession(), { wrapper: createWrapper() });

            expect(result.current.hasRagSources).toBe(false);
        });
    });

    describe("formatDateYMD", () => {
        test("formats epoch ms as a date string", () => {
            const result = formatDateYMD(1700000000000);
            expect(typeof result).toBe("string");
            expect(result.length).toBeGreaterThan(0);
            expect(result).not.toBe("N/A");
        });
    });
});
