import gzip
import hashlib
import json
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).with_name('shake-foldport-report.py')


class JointReportTest(unittest.TestCase):
    def test_exact_matches_and_missing_evidence(self):
        session = 'synthetic-session'
        key = hashlib.sha256(session.encode()).hexdigest()
        text = 'private synthetic original ' * 20
        marker = '[shaken ~99 tokens — recover: local://1.log (region 1)]'
        output = {'type': 'function_call_output', 'call_id': 'call_A', 'output': marker}
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            path = root / 'metrics.sqlite'
            with sqlite3.connect(path) as db:
                db.executescript('''
                    CREATE TABLE prompt_metrics (storage_group, session, requests, total_saved_tokens, snapshot);
                    CREATE TABLE prompt_steps (storage_group, session, request_id, at, snapshot);
                    CREATE TABLE prompt_replays (storage_group, session, request_id, at, digest);
                    CREATE TABLE prompt_replay_bodies (storage_group, session, digest, body);
                ''')
                db.execute('INSERT INTO prompt_metrics VALUES (?,?,?,?,?)', ('g', session, 6, 20, '{}'))
                rows = [
                    (1, 'reused', [output], {'savedTokens': 5, 'inputTokens': 17, 'sentTokens': 10}),
                    (2, 'reused', [output, output], {'savedTokens': 0, 'providerInputTokens': 0}),
                    (3, 'missing', [output], None),
                    (4, 'invalid', None, {'savedTokens': 2}),
                    (5, 'other-call', [{**output, 'call_id': 'call_B'}], {'savedTokens': 3}),
                ]
                for at, request, items, sample in rows:
                    if sample is not None:
                        db.execute('INSERT INTO prompt_steps VALUES (?,?,?,?,?)',
                                   ('g', session, request, at, json.dumps(sample)))
                    body = gzip.compress(json.dumps({'input': items}).encode()) if items else b'invalid'
                    db.execute('INSERT INTO prompt_replays VALUES (?,?,?,?,?)', ('g', session, request, at, at))
                    db.execute('INSERT INTO prompt_replay_bodies VALUES (?,?,?,?)', ('g', session, at, body))
            project = root / 'project'
            project.mkdir()
            journal = project / f'date_{session}.jsonl'
            journal.write_text('\n'.join(map(json.dumps, [
                {'type': 'message', 'id': 'entry', 'message': {'role': 'toolResult', 'toolCallId': 'call_A|wire',
                                                              'content': [{'type': 'text', 'text': text}]}},
                {'type': 'custom', 'customType': 'shake-delta-v1', 'data': {'ops': [
                    {'kind': 'toolResult', 'entryId': 'entry', 'toolCallId': 'call_A|wire', 'replacement': marker},
                ]}},
            ])))
            command = [sys.executable, str(SCRIPT), key, '--db', str(path), '--journal-root', str(root)]
            output_text = subprocess.check_output(command, text=True)
            self.assertNotIn(text, output_text)
            self.assertNotIn('local://', output_text)
            result = json.loads(output_text)
            delta = len(text.encode()) - len(marker.encode())
            self.assertEqual(result['shake']['journal_matched_output_text_bytes_saved'], delta * 2)
            self.assertEqual(result['shake']['distinct_journal_matched_tool_results'], 1)
            self.assertEqual(result['shake']['cooccurring_journal_matched_output_text_bytes_saved'], delta)
            self.assertEqual(result['shake']['visible_markers_without_journal_match'], 3)
            self.assertEqual(result['coverage']['recorded_requests_without_retained_replay'], 1)
            self.assertEqual(result['coverage']['unreadable_or_unsupported_replay_rows'], 1)
            self.assertEqual(result['coverage']['steps_with_provider_input'], 1)
            self.assertEqual(result['request_overlap']['unknown_foldport_attribution'], 1)
            self.assertEqual(result['request_overlap']['both_visible_shake_and_nonzero_foldport_attribution'], 2)
            self.assertEqual(result['foldport']['cooccurring_net_gateway_token_estimate'], 7)
            self.assertEqual(result['foldport']['retained_attributed_token_estimate'], 10)
            self.assertIsNone(result['combined_actual_token_savings'])
            journal.unlink()
            no_journal = json.loads(subprocess.check_output(command, text=True))
            self.assertFalse(no_journal['native_journal']['available'])
            self.assertNotIn('journal_matched_output_text_bytes_saved', no_journal['shake'])
            self.assertEqual(no_journal['request_overlap'], result['request_overlap'])


if __name__ == '__main__':
    unittest.main()
