#!/usr/bin/env python3
"""Report aggregate Shake and Foldport evidence from the local Dashboard Replay store."""

import argparse
from collections import Counter, defaultdict
import gzip
import hashlib
import json
from pathlib import Path
import re
import sqlite3
import sys


MARKER = re.compile(r"^\[shaken ~([0-9]+) tokens(?:[ \]—].*)?$", re.DOTALL)


def digest(text):
    return hashlib.sha256(text.encode()).digest()


def number(value):
    return value if type(value) is int else None


def journal_index(path):
    originals = {}
    proofs = defaultdict(set)
    counts = Counter()
    with path.open('rb') as stream:
        for line in stream:
            try:
                entry = json.loads(line)
            except (ValueError, UnicodeError):
                counts['unreadable_records'] += 1
                continue
            if not isinstance(entry, dict):
                counts['unreadable_records'] += 1
                continue
            message = entry.get('message') or {}
            if entry.get('type') == 'message' and message.get('role') == 'toolResult':
                content = message.get('content') or []
                if len(content) == 1 and content[0].get('type') == 'text':
                    text = content[0].get('text')
                    if isinstance(text, str):
                        originals[entry.get('id')] = (message.get('toolCallId'), len(text.encode()))
            if entry.get('customType') != 'shake-delta-v1':
                continue
            for op in (entry.get('data') or {}).get('ops', []):
                counts['operations'] += 1
                if op.get('kind') != 'toolResult':
                    counts['non_tool_result_operations'] += 1
                    continue
                call, replacement = op.get('toolCallId'), op.get('replacement')
                original = originals.get(op.get('entryId'))
                if original and isinstance(call, str) and call == original[0] and isinstance(replacement, str):
                    proof = (op['entryId'], original[1] - len(replacement.encode()))
                    # OMP may append a Responses item ID after the wire call ID.
                    proofs[(call.partition('|')[0], digest(replacement))].add(proof)
                else:
                    counts['tool_result_operations_without_original'] += 1
    return proofs, dict(counts)


def replay_outputs(body, proofs):
    wire = json.loads(body)
    if not isinstance(wire, dict):
        raise ValueError('invalid replay')
    input_items = wire.get('input')
    if not isinstance(input_items, list):
        raise ValueError('unsupported replay input')
    markers = 0
    unmatched_markers = 0
    matched = {}
    outputs = Counter(item.get('call_id') for item in input_items
                      if isinstance(item, dict) and item.get('type') == 'function_call_output'
                      and isinstance(item.get('call_id'), str))
    for item in input_items:
        if not isinstance(item, dict) or item.get('type') != 'function_call_output':
            continue
        call, text = item.get('call_id'), item.get('output')
        if not isinstance(text, str) or not isinstance(call, str):
            continue
        marker = MARKER.match(text)
        markers += bool(marker)
        candidates = proofs.get((call, digest(text))) if proofs and outputs[call] == 1 else None
        if candidates and len(candidates) == 1:
            entry, delta = next(iter(candidates))
            if entry in matched:
                raise ValueError('ambiguous replay entry')
            matched[entry] = delta
        else:
            unmatched_markers += bool(marker)
    return markers, matched, unmatched_markers


def report(db, group, session, journal):
    proofs, journal_counts = journal_index(journal) if journal else ({}, {})
    fold = Counter()
    matched_entries = set()
    shake = Counter(requests_with_visible_operations=0, visible_marker_occurrences=0,
                    journal_matched_output_occurrences=0, visible_markers_without_journal_match=0)
    coverage = Counter(retained_step_rows=0, retained_replay_rows=0, readable_replay_rows=0,
                       unreadable_or_unsupported_replay_rows=0, steps_with_provider_input=0,
                       steps_with_foldport_attribution=0, steps_with_foldport_input_and_sent=0)
    overlap = Counter(unknown_foldport_attribution=0,
                      both_visible_shake_and_nonzero_foldport_attribution=0,
                      visible_shake_zero_foldport_attribution=0,
                      nonzero_foldport_attribution_no_visible_shake=0,
                      neither_visible_shake_nor_nonzero_foldport_attribution=0)
    totals = db.execute('SELECT requests, total_saved_tokens, snapshot FROM prompt_metrics '
                        'WHERE storage_group=? AND session=?', (group, session)).fetchone()
    coverage['foldport_recorded_requests'] = totals[0]
    fold['session_reported_attributed_token_estimate'] = totals[1]
    latest = json.loads(totals[2])
    lifetime = latest.get('savingsAttributionTotals') or {}
    fold['session_first_token_estimate'] = number(lifetime.get('firstSavedTokens'))
    fold['session_replay_token_estimate'] = number(lifetime.get('replaySavedTokens'))
    if all(number(lifetime.get(key)) is not None for key in ('firstSavedTokens', 'replaySavedTokens')):
        fold['session_reported_minus_first_and_replay_token_estimates'] = (
            totals[1] - lifetime['firstSavedTokens'] - lifetime['replaySavedTokens'])
    tables = {row[0] for row in db.execute("SELECT name FROM sqlite_schema WHERE type='table'")}
    if 'prompt_steps' in tables:
        query = 'SELECT snapshot FROM prompt_steps WHERE storage_group=? AND session=?'
        for (raw,) in db.execute(query, (group, session)):
            coverage['retained_step_rows'] += 1
            step = json.loads(raw)
            estimate = number(step.get('savedTokens'))
            before = number(step.get('inputTokens'))
            after = number(step.get('sentTokens'))
            coverage['steps_with_provider_input'] += number(step.get('providerInputTokens')) is not None
            if estimate is not None:
                coverage['steps_with_foldport_attribution'] += 1
                fold['retained_attributed_token_estimate'] += estimate
            if before is not None and after is not None:
                coverage['steps_with_foldport_input_and_sent'] += 1
                fold['retained_net_gateway_token_estimate'] += before - after
    if {'prompt_replays', 'prompt_replay_bodies'} <= tables:
        query = ('SELECT p.snapshot, b.body FROM prompt_replays r '
                 'LEFT JOIN prompt_steps p USING(storage_group,session,request_id,at) '
                 'LEFT JOIN prompt_replay_bodies b USING(storage_group,session,digest) '
                 'WHERE r.storage_group=? AND r.session=?')
        if 'prompt_steps' not in tables:
            query = ('SELECT NULL, b.body FROM prompt_replays r '
                     'LEFT JOIN prompt_replay_bodies b USING(storage_group,session,digest) '
                     'WHERE r.storage_group=? AND r.session=?')
        for snapshot, body in db.execute(query, (group, session)):
            coverage['retained_replay_rows'] += 1
            try:
                if body is None:
                    raise ValueError('missing replay body')
                markers, matched, unmatched_markers = replay_outputs(gzip.decompress(body), proofs)
            except (OSError, ValueError, EOFError):
                coverage['unreadable_or_unsupported_replay_rows'] += 1
                continue
            coverage['readable_replay_rows'] += 1
            visible_shake = markers > 0 or bool(matched)
            shake['visible_marker_occurrences'] += markers
            shake['requests_with_visible_operations'] += visible_shake
            shake['journal_matched_output_occurrences'] += len(matched)
            shake['visible_markers_without_journal_match'] += unmatched_markers
            if matched:
                matched_entries.update(matched)
                shake['journal_matched_output_text_bytes_saved'] += sum(matched.values())
            step = json.loads(snapshot) if snapshot else {}
            estimate = number(step.get('savedTokens'))
            if estimate is None:
                overlap['unknown_foldport_attribution'] += 1
            elif visible_shake and estimate != 0:
                overlap['both_visible_shake_and_nonzero_foldport_attribution'] += 1
                if matched:
                    shake['cooccurring_journal_matched_output_text_bytes_saved'] += sum(matched.values())
                fold['cooccurring_attributed_token_estimate'] += estimate
                before = number(step.get('inputTokens'))
                after = number(step.get('sentTokens'))
                if before is not None and after is not None:
                    overlap['cooccurring_with_gateway_delta'] += 1
                    fold['cooccurring_net_gateway_token_estimate'] += before - after
            elif visible_shake:
                overlap['visible_shake_zero_foldport_attribution'] += 1
            elif estimate != 0:
                overlap['nonzero_foldport_attribution_no_visible_shake'] += 1
            else:
                overlap['neither_visible_shake_nor_nonzero_foldport_attribution'] += 1
    coverage['recorded_requests_without_retained_replay'] = totals[0] - coverage['retained_replay_rows']
    coverage['recorded_requests_without_retained_step'] = totals[0] - coverage['retained_step_rows']
    shake['distinct_journal_matched_tool_results'] = len(matched_entries)
    return {
        'coverage': dict(coverage), 'shake': dict(shake), 'foldport': dict(fold),
        'request_overlap': dict(overlap), 'native_journal': {'available': journal is not None, **journal_counts},
        'combined_actual_token_savings': None,
        'interpretation': [
            'Replay captures the final outbound request. Overlap counts co-occurrence per captured request. A missing Shake marker may reflect upstream rewriting or folding.',
            'Shake bytes are the signed original-to-replacement UTF-8 text delta for exact native-journal tool-result matches that survived in Replay, counted once per sent output. Other Shake edits and replaced or removed results lack a measured delta here.',
            'Foldport attribution and the gateway input-minus-sent delta are alternative token estimates over already-Shaken input. Co-occurrence is a subset of retained steps, and retained steps are a subset of the session. The first and replay totals are tracked separately and may leave a residual against the session reported total.',
            'Provider input usage is observed when present. Provider counterfactual token usage, same-result overlap hidden by Foldport, and a combined actual token saving are unavailable from these sources.',
        ],
    }


def locate_journal(root, session):
    if not re.fullmatch(r'[A-Za-z0-9_-]+', session):
        return None
    paths = [p for p in root.glob(f'*/*_{session}.jsonl')
             if p.is_file() and not p.is_symlink() and not p.parent.is_symlink()]
    return paths[0] if len(paths) == 1 else None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('session_key', help='64-character session key in the Foldport Dashboard URL')
    parser.add_argument('--db', type=Path, default=Path('~/.local/share/foldport/state/prompt-metrics.sqlite'),
                        help='Dashboard prompt-metrics SQLite database')
    parser.add_argument('--group', help='storage group when the key appears in more than one group')
    parser.add_argument('--journal', type=Path, help='override the native OMP session journal')
    parser.add_argument('--journal-root', type=Path, default=Path('~/.omp/agent/sessions'),
                        help='root for automatic native journal discovery')
    args = parser.parse_args()
    if not re.fullmatch(r'[a-fA-F0-9]{64}', args.session_key):
        parser.error('expected a 64-character hexadecimal Dashboard session key')
    key = bytes.fromhex(args.session_key)
    try:
        with sqlite3.connect(args.db.expanduser().resolve().as_uri() + '?mode=ro', uri=True) as db:
            db.execute('BEGIN')
            matches = [(group, session) for group, session in db.execute(
                'SELECT storage_group,session FROM prompt_metrics WHERE (? IS NULL OR storage_group=?)',
                (args.group, args.group)) if digest(session) == key]
            if len(matches) != 1:
                parser.exit(1, 'Session key not found or shared by multiple storage groups. Use --group to disambiguate.\n')
            group, session = matches[0]
            journal = args.journal.expanduser() if args.journal else locate_journal(args.journal_root.expanduser(), session)
            result = report(db, group, session, journal)
    except (OSError, sqlite3.Error, ValueError, TypeError, AttributeError, KeyError):
        parser.exit(1, 'Unable to read the Dashboard Replay database or native journal. Check paths and schema.\n')
    print(json.dumps({'session_key': key.hex(), **result}, indent=2, sort_keys=True))


if __name__ == '__main__':
    main()
