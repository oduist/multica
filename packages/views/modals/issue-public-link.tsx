"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { copyText } from "@multica/ui/lib/clipboard";
import { useLocale, useT } from "../i18n";

export function IssuePublicLinkDialog({ issueId, open, onClose, onOpenChangeComplete }: {
  issueId: string;
  open: boolean;
  onClose: () => void;
  onOpenChangeComplete: (open: boolean) => void;
}) {
  const { t } = useT("issues");
  const locale = useLocale();
  const client = useQueryClient();
  const wsId = useWorkspaceId();
  const key = ["issue-public-link", wsId, issueId] as const;
  const query = useQuery({
    queryKey: key,
    queryFn: () => api.issuePublicLink(issueId),
    enabled: open,
    retry: false,
    gcTime: 0,
    refetchInterval: 15000,
  });
  const mutation = useMutation({
    mutationFn: async (revoke: boolean) => {
      await client.cancelQueries({ queryKey: key });
      if (revoke) {
        await api.revokeIssuePublicLink(issueId);
        return null;
      }
      return api.issuePublicLink(issueId, "PUT");
    },
    onSuccess: (link) => client.setQueryData(key, link),
    onSettled: () => client.invalidateQueries({ queryKey: key }),
  });
  const link = query.data;
  const error = mutation.error ?? query.error;
  const copy = async () => {
    if (!link) return;
    if (await copyText(link.url)) toast.success(t(($) => $.detail.link_copied));
    else toast.error(t(($) => $.detail.link_copy_failed));
  };
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => { if (!next && !mutation.isPending) onClose(); }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t(($) => $.actions.public_link)}</DialogTitle>
          <DialogDescription>
            {link ? t(($) => $.actions.public_link_until, {
              time: new Date(link.expires_at).toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" }),
            }) : t(($) => $.actions.public_link_hint)}
          </DialogDescription>
        </DialogHeader>
        {link && (
          <Input
            readOnly
            value={link.url}
            aria-label={t(($) => $.actions.public_link)}
            onFocus={(event) => event.target.select()}
          />
        )}
        {error && <p role="alert">{error.message}</p>}
        <DialogFooter>
          {link ? (
            <>
              <Button variant="outline" disabled={mutation.isPending} onClick={() => mutation.mutate(true)}>
                {t(($) => $.actions.public_link_revoke)}
              </Button>
              <Button onClick={() => void copy()}>{t(($) => $.actions.copy_link)}</Button>
            </>
          ) : (
            <Button disabled={!query.isSuccess || mutation.isPending} onClick={() => mutation.mutate(false)}>
              {mutation.isPending ? t(($) => $.actions.public_link_creating) : t(($) => $.actions.public_link_create)}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
