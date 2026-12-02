#!/usr/bin/env python3
"""Apply NexoDesk session/transfer UX to the pinned native desktop source.

Runs after apply-desktop-overlay.py has copied Flutter modules. Safe to repeat;
unexpected upstream shapes fail closed instead of silently losing a feature.
"""
from pathlib import Path
import argparse
import json
import shutil

ROOT = Path(__file__).resolve().parents[1]


def replace(root, relative, old, new, marker=None):
    path = root / relative
    source = path.read_text(encoding="utf-8")
    if new in source or (marker is not None and marker in source):
        return
    if source.count(old) != 1:
        raise RuntimeError(f"Remote experience patch drift: {relative}: {old[:100]!r}")
    path.write_text(source.replace(old, new, 1), encoding="utf-8", newline="\n")


def apply(root):
    metadata = json.loads((root / "NEXODESK_UPSTREAM.json").read_text(encoding="utf-8"))
    if metadata.get("commit") != "95cca3f661f635b3cc85c04935fe8d96d8f432ef":
        raise RuntimeError("Remote experience patches require the pinned RustDesk source")
    source = ROOT / "desktop/overlays/libs/base/src/fs/nexo_rate_budget.rs"
    target = root / "libs/base/src/fs/nexo_rate_budget.rs"
    target.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(source, target)
    shutil.copy2(ROOT / "desktop/overlays/libs/base/src/fs/nexo_transfer_tests.rs",
        root / "libs/base/src/fs/nexo_transfer_tests.rs")
    toolbar = "flutter/lib/desktop/widgets/remote_toolbar.dart"
    replace(root, toolbar, "import 'package:flutter/material.dart';",
        "import 'package:flutter/material.dart';\nimport 'package:flutter_hbb/nexodesk/session_controls.dart';")
    replace(root, toolbar, "      final menuChildren = <Widget>[\n        _screenAdjustor.adjustWindow(context),",
        "      final menuChildren = <Widget>[\n        MenuItemButton(\n          onPressed: () => showNexoSessionSettings(context, ffi),\n          child: const Text('会话体验与连接指标'),\n        ),\n        const Divider(),\n        _screenAdjustor.adjustWindow(context),")

    model = "flutter/lib/models/model.dart"
    replace(root, model, "import 'dart:async';", "import 'dart:async';\nimport 'package:flutter_hbb/nexodesk/remote_policy.dart';\nimport 'package:flutter_hbb/nexodesk/remote_preferences.dart';")
    replace(root, model, "      _reconnects *= 2;", "      _reconnects = nexoReconnectDelay(_reconnects);")
    replace(root, model, "    if (!isCache) {\n      tryUseAllMyDisplaysForTheRemoteSession(peerId);\n    }",
        "    if (!isCache) {\n      final nexoFfi = parent.target;\n      if (nexoFfi != null) unawaited(initializeNexoPeerPreferences(nexoFfi));\n      tryUseAllMyDisplaysForTheRemoteSession(peerId);\n    }")

    files = "flutter/lib/models/file_model.dart"
    replace(root, files, "import 'dart:async';", "import 'dart:async';\nimport 'package:flutter_hbb/nexodesk/remote_policy.dart';\nimport 'package:flutter_hbb/nexodesk/transfer_retry.dart';")
    replace(root, files, "  static final JobID jobID = JobID();", "  static final JobID jobID = JobID();\n  final nexoRetries = NexoTransferRetryActions();")
    replace(root, files, "    for (final (from, jobID) in transferJobs) {\n      bind.sessionSendFiles(", """    for (final (from, jobID) in transferJobs) {
      final retrySource = Entry()
        ..path = from.path ..name = from.name ..size = from.size
        ..entryType = from.entryType ..modifiedTime = from.modifiedTime;
      final retryDestination = DirectoryData(FileDirectory()..path = toPath,
          DirectoryOptions(isWindows: isWindows, showHidden: showHidden));
      jobController.nexoRetries.remember(jobID, () async {
        final selected = SelectedItems(isLocal: isLocal)..add(retrySource);
        await sendFiles(selected, retryDestination);
      });
      bind.sessionSendFiles(""")
    replace(root, files, "PathUtil.getOtherSidePath(directory.value.path, path,\n            options.value.isWindows, toPath, isWindows)",
        "PathUtil.getOtherSidePath(PathUtil.dirname(item.path, options.value.isWindows), path,\n            options.value.isWindows, toPath, isWindows)")
    replace(root, files, "  double get percent =>\n      totalSize > 0 ? (finishedSize.toDouble() / totalSize) : 0.0;",
        "  double get percent => nexoTransferFraction(finishedSize, totalSize);")
    # Completed jobs need no retry closure; failed jobs retain their validated source.
    replace(root, files, "    if (job.state == JobState.done || job.state == JobState.error) {\n      unregisterTransferConflictJob(id);\n    }\n    if (job.type == JobType.deleteDir)",
        "    if (job.state == JobState.done || job.state == JobState.error) {\n      unregisterTransferConflictJob(id);\n    }\n    if (job.state == JobState.done) nexoRetries.forget(id);\n    if (job.type == JobType.deleteDir)")
    replace(root, files, "  Future<void> cancelJob(int id) async {\n    unregisterTransferConflictJob(id);",
        "  Future<void> cancelJob(int id) async {\n    nexoRetries.forget(id);\n    unregisterTransferConflictJob(id);")
    replace(root, files, "    unregisterTransferConflictJob(id);\n    await bind.sessionCancelJob(sessionId: sessionId, actId: id);",
        "    unregisterTransferConflictJob(id);\n    final index = getJob(id);\n    if (index >= 0) {\n      final job = jobTable[index];\n      if (job.type == JobType.transfer && job.state != JobState.done && job.state != JobState.error) {\n        job.state = JobState.done;\n        job.err = 'cancel';\n        jobTable.refresh();\n      }\n    }\n    await bind.sessionCancelJob(sessionId: sessionId, actId: id);")
    replace(root, files, "    jobTable.clear();\n", "    nexoRetries.clear();\n    jobTable.clear();\n")

    page = "flutter/lib/desktop/pages/file_manager_page.dart"
    replace(root, page, "import 'dart:async';", "import 'dart:async';\nimport 'package:flutter_hbb/nexodesk/transfer_panel.dart';")
    replace(root, page, "              Flexible(flex: 2, child: statusList())",
        "              Flexible(flex: 2, child: NexoTransferPane(peerId: widget.id, controller: jobController, child: statusList()))")
    replace(root, page, "                              Offstage(\n                                offstage: item.type != JobType.transfer ||",
        "                              nexoTransferEstimate(item),\n                              Offstage(\n                                offstage: item.type != JobType.transfer ||")
    replace(root, page, "                          children: [\n                            Offstage(\n                              offstage: item.state != JobState.paused,",
        "                          children: [\n                            if (item.state == JobState.error && jobController.nexoRetries.contains(item.id))\n                              IconButton(tooltip: '按原路径重试', icon: const Icon(Icons.refresh),\n                                onPressed: () => retryNexoTransfer(context, jobController, item.id)),\n                            Offstage(\n                              offstage: item.state != JobState.paused,")
    replace(root, page, "                                jobController.jobTable.removeAt(index);\n                                jobController.cancelJob(item.id);",
        "                                jobController.cancelJob(item.id);\n                                jobController.jobTable.removeAt(index);")

    # Main GUI, service and connection-manager run in separate processes on
    # Windows. Explicitly update a running CM so its shared reader sees the new
    # limit too; do not wait for a restart or broadcast unrelated configuration.
    replace(root, "src/ui_interface.rs", "        ipc::set_options(options.clone()).ok();",
        "        ipc::set_options(options.clone()).ok();\n        #[cfg(feature = \"flutter\")]\n        if key == \"nexo-upload-limit-kib\" {\n            send_to_cm(&ipc::Data::Config((key.clone(), Some(value.clone()))));\n        }")
    replace(root, "src/ui_cm_interface.rs", "                                Data::Theme(dark) => {",
        "                                Data::Config((key, Some(value))) if key == \"nexo-upload-limit-kib\" => {\n                                    Config::set_option(key, value);\n                                }\n                                Data::Theme(dark) => {")

    fs = "libs/base/src/fs.rs"
    replace(root, fs, "static NEXT_JOB_ID: AtomicI32 = AtomicI32::new(1);", """static NEXT_JOB_ID: AtomicI32 = AtomicI32::new(1);

#[path = "fs/nexo_rate_budget.rs"]
mod nexo_rate_budget;

struct NexoUploadBudget {
    budget: nexo_rate_budget::ByteBudget,
    checked: Option<std::time::Instant>,
    rate: u64,
}
lazy_static::lazy_static! {
    static ref NEXO_UPLOAD_BUDGET: std::sync::Mutex<NexoUploadBudget> =
        std::sync::Mutex::new(NexoUploadBudget {
            budget: nexo_rate_budget::ByteBudget::new(std::time::Instant::now()),
            checked: None, rate: 0,
        });
}
struct NexoUploadPermit { rate: u64, reserved: usize, used: usize }
impl Drop for NexoUploadPermit {
    fn drop(&mut self) {
        let mut state = NEXO_UPLOAD_BUDGET.lock().unwrap_or_else(|e| e.into_inner());
        state.budget.refund(self.rate, self.reserved.saturating_sub(self.used));
    }
}
fn nexo_reserve_upload() -> Option<NexoUploadPermit> {
    let now = std::time::Instant::now();
    let mut state = NEXO_UPLOAD_BUDGET.lock().unwrap_or_else(|e| e.into_inner());
    if state.checked.map_or(true, |checked| now.duration_since(checked) >= Duration::from_millis(500)) {
        state.checked = Some(now);
        // Bound malformed/extreme settings. Zero means unlimited.
        state.rate = Config::get_option("nexo-upload-limit-kib")
            .parse::<u64>().ok().filter(|n| (32..=1048576).contains(n))
            .unwrap_or(0) * 1024;
    }
    let rate = state.rate;
    let reserved = if rate == 0 { 128 * 1024 } else { nexo_rate_budget::BURST_BYTES };
    if !state.budget.reserve(rate, reserved, now) { return None; }
    Some(NexoUploadPermit { rate, reserved, used: 0 })
}""", marker="struct NexoUploadBudget {")
    replace(root, fs, "        const BUF_SIZE: usize = 128 * 1024;\n        let mut buf: Vec<u8> = vec![0; BUF_SIZE];",
        "        // No await/sleep when throttled: return to the connection event loop.\n        let mut upload_permit = match nexo_reserve_upload() {\n            Some(permit) => permit,\n            None => return Ok(None),\n        };\n        let buf_size = upload_permit.reserved;\n        let mut buf: Vec<u8> = vec![0; buf_size];", marker="let mut upload_permit = match nexo_reserve_upload(")
    replace(root, fs, "                    if n == 0 || offset == BUF_SIZE {", "                    if n == 0 || offset == buf_size {")
    replace(root, fs, "        unsafe { buf.set_len(offset) };", "        upload_permit.used = offset;\n        unsafe { buf.set_len(offset) };")
    replace(root, fs, "pub struct TransferJob {", "pub struct TransferJob {\n    #[serde(skip)]\n    nexo_upload: NexoUploadParticipant,")
    replace(root, fs, "struct NexoUploadPermit { rate: u64, reserved: usize, used: usize }", """// Independent of protocol job IDs, which can collide between peer connections.
static NEXO_UPLOAD_ID: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(1);
#[derive(Default, Debug)]
struct NexoUploadParticipant { id: u64 }
impl Drop for NexoUploadParticipant {
    fn drop(&mut self) {
        if self.id != 0 {
            NEXO_UPLOAD_BUDGET.lock().unwrap_or_else(|e| e.into_inner()).budget.cancel(self.id);
        }
    }
}
struct NexoUploadPermit { rate: u64, reserved: usize, used: usize }""", marker="struct NexoUploadParticipant {")
    replace(root, fs, "fn nexo_reserve_upload() -> Option<NexoUploadPermit> {",
        "fn nexo_reserve_upload(participant: &mut NexoUploadParticipant) -> Option<NexoUploadPermit> {")
    replace(root, fs, "    if !state.budget.reserve(rate, reserved, now) { return None; }",
        "    if rate != 0 && participant.id == 0 {\n        participant.id = NEXO_UPLOAD_ID.fetch_add(1, Ordering::Relaxed);\n    }\n    if !state.budget.reserve(rate, participant.id, reserved, now) { return None; }")
    replace(root, fs, "        let mut upload_permit = match nexo_reserve_upload() {",
        "        let mut upload_permit = match nexo_reserve_upload(&mut self.nexo_upload) {")
    replace(root, fs, "struct NexoUploadParticipant { id: u64 }",
        "struct NexoUploadParticipant { id: u64, throttled: bool }")
    replace(root, fs, "    pub async fn read(&mut self) -> ResultType<Option<FileTransferBlock>> {",
        "    pub async fn read(&mut self) -> ResultType<Option<FileTransferBlock>> {\n        self.nexo_upload.throttled = false;")
    replace(root, fs, "        let mut upload_permit = match nexo_reserve_upload(&mut self.nexo_upload) {\n            Some(permit) => permit,\n            None => return Ok(None),\n        };",
        "        let mut upload_permit = match nexo_reserve_upload(&mut self.nexo_upload) {\n            Some(permit) => permit,\n            None => {\n                self.nexo_upload.throttled = true;\n                return Ok(None);\n            }\n        };")
    replace(root, fs, "    pub fn job_completed(&self) -> bool {",
        "    pub fn job_completed(&self) -> bool {\n        if self.nexo_upload.throttled { return false; }")
    replace(root, fs, "mod download_tests;", "mod download_tests;\n\n#[cfg(test)]\n#[path = \"fs/nexo_transfer_tests.rs\"]\nmod nexo_transfer_tests;")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("source", type=Path)
    apply(parser.parse_args().source.resolve())
    print("NexoDesk remote experience patches applied")
