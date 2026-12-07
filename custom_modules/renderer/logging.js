/*
 * © 2024 AxonOps Limited. All rights reserved.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

/**
 * This module is calling the `logging` shim of the Go build (`go/cmd/workbench/shim/main-logging.js`, aliased in `tools/bundle/build.mjs`)
 * By calling the module in this way we keep the consistency of calling modules of each thread
 */
module.exports = {
  ...require('../main/logging')
}
