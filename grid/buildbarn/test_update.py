import unittest
from pathlib import Path
from unittest.mock import patch

import update


class GridPins(unittest.TestCase):
    def test_every_provider_image_has_a_digest(self):
        text = Path("grid/buildbarn/compose.yaml").read_text()
        update.check_images(text)
        with self.assertRaises(ValueError):
            update.check_images(text.replace("@sha256:", "@invalid:", 1))

    def test_release_tag_matches_commit(self):
        ref = "1ff820109851fb37e821fc8a8d9d38a3779293c4"
        tag = "20261223T194455Z-1ff8201"
        with patch.object(update, "run", return_value=ref + "\trefs/tags/" + tag):
            self.assertEqual(update.latest("bb-remote-execution"), tag)
        with patch.object(update, "run", return_value=ref + "\trefs/tags/" + tag[:-1] + "2"):
            with self.assertRaises(ValueError):
                update.latest("bb-remote-execution")

    def test_worker_and_scheduler_must_match(self):
        text = Path("grid/buildbarn/compose.yaml").read_text()
        with self.assertRaises(ValueError):
            update.check_images(text.replace("bb-worker:20", "bb-worker:19"))

    def test_library_and_all_its_images_share_a_release(self):
        text = update.COMPOSE.read_text()
        update.check_images(text)
        with self.assertRaises(ValueError):
            update.check_images(text.replace("bb-scheduler:20", "bb-scheduler:19"))
        with self.assertRaises(ValueError):
            update.check_images(text.replace("bb-storage:20", "bb-storage:19"))
