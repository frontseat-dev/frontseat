import json
import unittest
from pathlib import Path
from unittest.mock import patch

import update


class GridPins(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        config = json.loads(update.run("docker", "compose", "-f", str(update.COMPOSE),
                                       "config", "--format", "json"))
        cls.services = config["services"]
        cls.runners = {name: service for name, service in cls.services.items()
                       if name.startswith("runner-arm64-")}

    def test_each_recording_slot_has_its_own_mount_and_socket(self):
        recorder = {v["target"]: v["source"] for v in self.services["recorder"]["volumes"]}
        mounts, sockets = set(), set()
        for slot in ("observe", "observe-2", "observe-3", "observe-4", "changes"):
            runner = self.runners["runner-arm64-" + slot]
            self.assertEqual(runner["network_mode"], "none")
            volumes = {v["target"]: v for v in runner["volumes"]}
            self.assertNotIn("/tmp", volumes)
            self.assertEqual(runner.get("tmpfs"), ["/tmp:rw,exec,nosuid,nodev,mode=1777,size=4g"])
            self.assertEqual(volumes["/slot"]["bind"]["propagation"], "rslave")
            self.assertEqual(volumes["/slot"]["source"], recorder["/slots/" + slot])
            self.assertEqual(volumes["/worker"]["source"], recorder["/sockets/" + slot])
            mounts.add(volumes["/slot"]["source"])
            sockets.add(volumes["/worker"]["source"])
        self.assertEqual(len(mounts), 5)
        self.assertEqual(len(sockets), 5)

    def test_only_the_recorder_mounts_the_input_cache(self):
        mounts = [(name, v["target"]) for name, service in self.services.items()
                  for v in service.get("volumes", [])
                  if v["type"] == "volume" and v["source"] == "recorder-inputs"]
        self.assertEqual(mounts, [("recorder", "/backing")])

    def test_every_provider_image_has_a_digest(self):
        text = Path("grid/buildbarn/compose.yaml").read_text()
        update.check_images(text)
        with self.assertRaises(ValueError):
            update.check_images(text.replace("@sha256:", "@invalid:", 1))

    def test_stock_runner_is_installed_read_only_on_all_queues(self):
        text = update.COMPOSE.read_text()
        self.assertIn("image: ghcr.io/buildbarn/bb-runner-installer:", text)
        self.assertIn('/bb/bb_runner', text)
        for runner in self.runners.values():
            binary = next(v for v in runner["volumes"] if v["target"] == "/bb")
            self.assertEqual(binary["source"], "runner-bin")
            self.assertTrue(binary["read_only"])
        self.assertNotIn('build/grid/', Path("grid/buildbarn/Dockerfile").read_text())
        with self.assertRaises(ValueError):
            update.check_images(text.replace("bb-runner-installer:2", "bb-runner-installer:1"))

    def test_dev_container_uses_the_grid_toolchain(self):
        base = next(line.split()[1] for line in Path(".devcontainer/Dockerfile").read_text().splitlines()
                    if line.startswith("FROM "))
        for runner in self.runners.values():
            self.assertEqual(runner["image"], base)

    def test_release_tag_matches_commit(self):
        ref = "1ff820109851fb37e821fc8a8d9d38a3779293c4"
        tag = "20261223T194455Z-1ff8201"
        with patch.object(update, "run", return_value=ref + "\trefs/tags/" + tag):
            self.assertEqual(update.latest("bb-remote-execution"), tag)
        with patch.object(update, "run", return_value=ref + "\trefs/tags/" + tag[:-1] + "2"):
            with self.assertRaises(ValueError):
                update.latest("bb-remote-execution")

    def test_execution_release_stays_with_recording_fork(self):
        old = "20261223T194455Z-1ff8201"
        new = "20261224T194455Z-abcdef0"
        refs = "1ff820109851fb37e821fc8a8d9d38a3779293c4\trefs/tags/" + old
        refs += "\nabcdef0123456789abcdef0123456789abcdef01\trefs/tags/" + new
        with patch.object(update, "run", return_value=refs):
            self.assertEqual(update.latest("bb-storage"), new)
            self.assertEqual(update.latest("bb-remote-execution", "v0.0.0-20261223194455-1ff820109851"), old)
            with self.assertRaisesRegex(ValueError, "recorder"):
                update.latest("bb-remote-execution", "v0.0.0-20261223194455-000000000000")

    def test_scheduler_and_recorder_use_workspace_binaries(self):
        for name, binary in (("scheduler", "bb_scheduler"), ("recorder", "bb_worker")):
            service = self.services[name]
            self.assertEqual(Path(service["build"]["context"]).resolve(), Path("target/grid").resolve())
            self.assertIn(binary, Path("mise.toml").read_text())
        frontend = Path("grid/buildbarn/config/frontend.jsonnet").read_text()
        for header in ("frontseat-cpu", "frontseat-memory-bytes"):
            self.assertIn(f'"{header}": incomingGRPCMetadata."{header}"', frontend)

    def test_storage_checks_chunk_presence_before_reporting_a_hit(self):
        storage = Path("grid/buildbarn/config/storage.jsonnet").read_text()
        self.assertRegex(storage, r"chunkMappingStorage:\s*\{\s*chunkMappingValidating:")

    def test_worker_and_runner_must_match(self):
        text = Path("grid/buildbarn/compose.yaml").read_text()
        with self.assertRaises(ValueError):
            update.check_images(text.replace("bb-worker:20", "bb-worker:19"))

    def test_library_and_all_its_images_share_a_release(self):
        text = update.COMPOSE.read_text()
        update.check_images(text)
        with self.assertRaises(ValueError):
            update.check_images(text.replace("bb-runner-installer:20", "bb-runner-installer:19"))
        with self.assertRaises(ValueError):
            update.check_images(text.replace("bb-storage:20", "bb-storage:19"))
