import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest.mock import MagicMock, patch


ROOT = Path(__file__).resolve().parents[2]
BOT_PATH = ROOT / "integrations" / "telegram_bot.py"


def load_bot_module():
    spec = importlib.util.spec_from_file_location("telegram_bot", BOT_PATH)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


tb = load_bot_module()


class TelegramBotSecurityTests(unittest.TestCase):
    VALID_TOKEN = "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZ123456"

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.store_path = str(Path(self.tmp.name) / "sales.json")
        self.api = MagicMock(spec=tb.HyperDNSClient)
        self.api.api_key = "hdns_live_supersecretapikey12345678"
        self.bot = tb.HyperDNSTelegramBot(
            self.VALID_TOKEN,
            self.api,
            admin_chat_ids={9001},
            store_path=self.store_path,
        )
        self.sent = []
        self.bot.send_message = lambda chat_id, text, reply_markup=None: (
            self.sent.append((chat_id, text, reply_markup)) or {"ok": True}
        )
        self.bot.answer_callback = lambda qid, text="": None

    def tearDown(self):
        self.bot.close()

    def test_parse_admin_chat_ids_rejects_malformed(self):
        self.assertEqual(tb.parse_admin_chat_ids("123, -456, --789, abc, , 42"), {123, -456, 42})

    def test_validate_api_base_and_bot_token(self):
        self.assertEqual(tb.validate_api_base("http://127.0.0.1:8080/api/v2/"), "http://127.0.0.1:8080/api/v2")
        for bad_url in ("file:///etc/passwd", "http://user:pass@127.0.0.1:8080/api/v2", "ftp://1.2.3.4", ""):
            with self.assertRaises(ValueError):
                tb.validate_api_base(bad_url)
        for bad_tok in ("", "not-a-token", "12345:abc/../../evil"):
            with self.assertRaises(ValueError):
                tb.validate_bot_token(bad_tok)

    def test_client_id_rejects_path_traversal(self):
        client = tb.HyperDNSClient("http://127.0.0.1:8080/api/v2", "hdns_live_test")
        self.addCleanup(client.close)
        for bad_id in ("", "../status", "a/b", "a?x=1", " id"):
            with self.assertRaises(ValueError):
                client._encode_client_id(bad_id)
        self.assertEqual(client._encode_client_id("client-100_a"), "client-100_a")

    def test_admin_check_uses_sender_not_group_chat_id(self):
        # Non-admin user inside a chat whose chat_id matches an admin ID cannot run /flush
        self.bot.process_message({
            "chat": {"id": 9001, "type": "group"},
            "from": {"id": 55555},
            "text": "/flush",
        })
        self.api.flush_cache.assert_not_called()

        # Actual admin user CAN run /flush
        self.api.flush_cache.return_value = True
        self.bot.process_message({
            "chat": {"id": 9001, "type": "private"},
            "from": {"id": 9001},
            "text": "/flush",
        })
        self.api.flush_cache.assert_called_once()

    def test_link_rejects_client_id_and_uuid_only_accepts_secret_token(self):
        secret_tok = "hdns_sub_0123456789abcdef01234567"
        self.api.list_clients.return_value = [{
            "id": "1",
            "uuid": "11111111-2222-4333-8444-555555555555",
            "token": secret_tok,
            "name": "Victim",
        }]
        self.api.get_status.return_value = {"public_ip": "198.51.100.10"}

        # Predictable ID must NOT hijack subscription
        self.bot.process_message({"chat": {"id": 77}, "from": {"id": 77}, "text": "/link 1"})
        self.assertNotIn("77", self.bot.store.data["user_clients"])

        # Public UUID must NOT hijack subscription
        self.bot.process_message({
            "chat": {"id": 77},
            "from": {"id": 77},
            "text": "/link 11111111-2222-4333-8444-555555555555",
        })
        self.assertNotIn("77", self.bot.store.data["user_clients"])

        # Exact secret token succeeds
        self.bot.process_message({"chat": {"id": 77}, "from": {"id": 77}, "text": f"/link {secret_tok}"})
        self.assertEqual(self.bot.store.data["user_clients"]["77"], "1")

    def test_setip_validates_ip_and_escapes_html(self):
        self.bot.store.data["user_clients"]["77"] = "1"
        self.bot.process_message({"chat": {"id": 77}, "from": {"id": 77}, "text": "/setip <b>evil</b>"})
        self.api.update_client.assert_not_called()

        self.bot.process_message({"chat": {"id": 77}, "from": {"id": 77}, "text": "/setip 127.0.0.1"})
        self.api.update_client.assert_not_called()

        self.bot.process_message({"chat": {"id": 77}, "from": {"id": 77}, "text": "/setip 198.51.100.25"})
        self.api.update_client.assert_called_once_with("1", {"allowed_ips": ["198.51.100.25"]})

    def test_receipt_alert_escapes_html_and_limits_pending_orders(self):
        for i in range(tb.MAX_PENDING_ORDERS_PER_USER + 2):
            self.bot.store.set_state(77, "waiting_receipt:plan_1m")
            self.bot.process_message({
                "chat": {"id": 77},
                "from": {"id": 77, "first_name": "<a href='x'>Attacker</a>", "username": "bad<user>"},
                "text": f"receipt <script>alert({i})</script>",
            })
        pending = [o for o in self.bot.store.data["orders"].values() if o["user_id"] == 77]
        self.assertEqual(len(pending), tb.MAX_PENDING_ORDERS_PER_USER)
        admin_msgs = [text for cid, text, _ in self.sent if cid == 9001]
        self.assertTrue(admin_msgs)
        for msg in admin_msgs:
            self.assertNotIn("<a href='x'>", msg)
            self.assertNotIn("<script>", msg)
            self.assertIn("&lt;a href=&#x27;x&#x27;&gt;", msg)

    def test_error_messages_do_not_leak_secrets_or_raw_exceptions(self):
        self.api.get_status.side_effect = RuntimeError(
            f"connection failed to https://api.telegram.org/bot{self.VALID_TOKEN}/x with {self.api.api_key}"
        )
        redacted = self.bot._safe_error(self.api.get_status.side_effect)
        self.assertNotIn(self.VALID_TOKEN, redacted)
        self.assertNotIn(self.api.api_key, redacted)

        self.bot.process_message({"chat": {"id": 9001}, "from": {"id": 9001}, "text": "/status"})
        self.assertEqual(len(self.sent), 1)
        self.assertNotIn(self.VALID_TOKEN, self.sent[0][1])
        self.assertNotIn(self.api.api_key, self.sent[0][1])
        self.assertNotIn("RuntimeError", self.sent[0][1])

    def test_add_command_handles_invalid_numbers_without_crashing(self):
        self.bot.process_message({"chat": {"id": 9001}, "from": {"id": 9001}, "text": "/add bob 30 notanumber 2"})
        self.api.create_client.assert_not_called()
        self.bot.process_message({"chat": {"id": 9001}, "from": {"id": 9001}, "text": "/add bob -5 10 2"})
        self.api.create_client.assert_not_called()

    def test_http_requests_always_pass_timeout_and_disable_redirects(self):
        client = tb.HyperDNSClient("http://127.0.0.1:8080/api/v2", "hdns_live_test")
        self.addCleanup(client.close)
        mock_resp = MagicMock()
        mock_resp.json.return_value = {"flushed": True}
        client.session.request = MagicMock(return_value=mock_resp)
        self.assertTrue(client.flush_cache())
        _, kwargs = client.session.request.call_args
        self.assertEqual(kwargs["timeout"], tb.API_TIMEOUT)
        self.assertIs(kwargs["allow_redirects"], False)

    def test_link_requires_account_secret_when_set(self):
        token = "hdns_sub_0123456789abcdef01234567"
        self.api.list_clients.return_value = [{"id": "1", "token": token, "register_secret": "abc123"}]
        self.api.get_status.return_value = {"subscription_origin": "https://sub.example.org:9445"}
        for suffix in ("", " invalid", " abc123"):
            self.bot.process_message({"chat": {"id": 77}, "from": {"id": 77}, "text": f"/link {token}{suffix}"})
            self.assertEqual("77" in self.bot.store.data["user_clients"], suffix == " abc123")

    def test_card_uses_public_portal_not_panel(self):
        status = {"subscription_origin": "https://sub.example.org:9445/", "public_ip": "192.0.2.1"}
        card = self.bot.format_client_card({"id": "1", "token": "abc/123"}, status)
        self.assertIn("https://sub.example.org:9445/sub/abc%2F123", card)
        self.assertNotIn("/ip/", card)

    def test_v2_pagination_and_empty_delete(self):
        base = "https://panel.example.org:24444/0123456789abcdef/api/v2"
        client = tb.HyperDNSClient(tb.validate_api_base(base), "hdns_live_test")
        self.addCleanup(client.close)
        responses = [MagicMock(status_code=200), MagicMock(status_code=200), MagicMock(status_code=204)]
        responses[0].json.return_value = {"items": [{"id": "a"}], "next_cursor": "200"}
        responses[1].json.return_value = {"items": [{"id": "b"}]}
        client.session.request = MagicMock(side_effect=responses)
        self.assertEqual(client.list_clients(), [{"id": "a"}, {"id": "b"}])
        self.assertTrue(client.delete_client("a"))
        calls = client.session.request.call_args_list
        self.assertEqual(calls[0].kwargs["params"]["limit"], 200)
        self.assertEqual(calls[1].kwargs["params"]["cursor"], "200")
        self.assertEqual(calls[2].args, ("DELETE", base + "/clients/a"))
        responses[2].json.assert_not_called()

    @patch.object(tb, "PAYMENT_CARD_NUMBER", "")
    @patch.object(tb, "PAYMENT_CRYPTO_WALLET", "")
    def test_old_payment_buttons_cannot_start_unconfigured_purchase(self):
        for data in ("menu_buy", "plan_plan_1m", "pay_receipt_plan_1m"):
            self.bot.process_callback_query({"id": "a", "from": {"id": 77}, "data": data,
                                             "message": {"chat": {"id": 77, "type": "private"}}})
            self.assertIn("اطلاعات پرداخت", self.sent[-1][1])
        self.assertFalse(self.bot.store.get_state(77))


if __name__ == "__main__":
    unittest.main(verbosity=2)
