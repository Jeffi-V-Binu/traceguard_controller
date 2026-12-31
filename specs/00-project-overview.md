# TraceGuard: OpenTelemetry-Driven Chaos Engineering for Exception Validation

## 1. Is this a good project for a final-year KTU student?
**Absolutely YES. This is an A+ project.** 
Most B.Tech projects are standard web applications (e-commerce, hospital management) or basic Machine Learning models. **TraceGuard** falls under **Site Reliability Engineering (SRE), Chaos Engineering, and Distributed Systems**. These are highly advanced, extremely sought-after skills in top product companies (Google, Amazon, Netflix). By referencing a real IEEE research paper (CHAOSMACHINE) and modernizing it with cloud-native standards (OpenTelemetry, Go, Node.js), you are showing Prof. Anju and external examiners that you have a deep, professional-level understanding of modern software engineering.

---

## 2. What Exactly is TraceGuard?
Modern applications rely heavily on `try-catch` blocks to handle errors. However, developers rarely know if their `try-catch` blocks actually work in production under real failure conditions. Sometimes an error is caught, but the system silently fails without logging anything—creating a "production blind spot."

**TraceGuard** is a developer tool that automatically and safely injects failures (exceptions) directly into a Node.js application's `try-catch` blocks. It then uses **OpenTelemetry** to trace exactly how the application reacted to that failure, automatically classifying the block as safe or dangerous.

---

## 3. Technology Stack
*   **Target Application Environment:** Node.js, TypeScript/JavaScript
*   **Chaos Injector (CLI):** Node.js CLI with Babel (for AST Code Transformation)
*   **Chaos Brain & Telemetry Receiver:** Go (Golang)
*   **Observability & Dashboard:** OpenTelemetry (OTel), Prometheus, Grafana
*   **Deployment / Distribution:** Docker & Docker Compose

---

## 4. How to Divide Work for a Group of 4
1.  **The Code Transformer (Node.js/AST Engineer):** 
    Builds the `traceguard-cli` tool. Writes the Babel AST logic that reads a developer's source code, finds `try-catch` blocks, and injects the "Chaos Trap" into the code before it runs.
2.  **The Controller Engine (Go-lang Engineer):** 
    Builds the Go backend that receives HTTP/gRPC requests from the Chaos Traps to decide *when* to inject an error. Also builds the logic to receive OpenTelemetry data.
3.  **The Telemetry Analyst (Data/Logic Engineer):** 
    Works inside the Go backend to process the incoming OTel spans. Writes the algorithm that classifies a `try-catch` block into one of the four categories (Silent, Observable, Debuggable, Resilient) based on HTTP status codes and logs.
4.  **The DevOps & UI Engineer:** 
    Configures Prometheus and builds the Grafana dashboards. Creates the `docker-compose.yml` distribution package. Builds a small custom "Ticket Booking App" (Node.js microservices) to serve as the final demonstration for the college presentation.

---

## 5. How TraceGuard Works (A to Z Execution Flow)
1.  **Code Transformation:** The tool parses the developer's Node.js source code. Whenever it sees `try { ... } catch (e) { ... }`, it automatically modifies the code in memory to look like: `try { await TraceGuard.trap("block_1"); ... }`.
2.  **Execution:** The Node.js application starts up normally.
3.  **The Trap Trigger:** When the execution reaches `block_1`, the `TraceGuard.trap` makes a lightning-fast network call to the **Go Controller**.
4.  **Chaos Injection:** The Go Controller checks its configuration and replies: *"Yes, inject a Database Timeout exception here."*
5.  **Exception Thrown:** The trap throws the exception. The developer's `catch (e)` block handles it (either well or poorly).
6.  **Telemetry Capture:** The standard OpenTelemetry SDK attached to the Node.js app automatically records everything (Did the app crash? Did it log an error? Did it return HTTP 200 or 500?).
7.  **Classification:** OTel sends this trace data back to the Go Controller. The Controller analyzes the trace and classifies the `try-catch` block.
8.  **Visualization:** The results are pushed to Prometheus/Grafana, showing the developer a real-time risk report.

---

## 6. How the End-User (Developer) Experiences TraceGuard
Your goal is to make this tool easy for a developer to use on their own laptop during the development or testing phase.

1.  **Install:** The developer installs your tool via `npm install -g traceguard-cli`.
2.  **Initialize:** The dev navigates to their Node.js project and runs `traceguard init`. This generates a `docker-compose.yml` file containing your Go Controller, Prometheus, and Grafana.
3.  **Start Dashboard:** The dev runs `docker-compose up -d`. The TraceGuard backend is now running locally.
4.  **Run App with Chaos:** The dev runs `traceguard run server.js`. Their Node application starts, and TraceGuard automatically begins injecting faults.
5.  **View Results:** The CLI prints: `TraceGuard active. View Risk Report at http://localhost:3000`. The developer opens Grafana and instantly sees which of their `try-catch` blocks are dangerously failing silently!

---

## 7. The Four Resilience Categories (Your Core Logic)
When the Go Controller analyzes the OTel traces, it uses this logic:
*   🔴 **Silent (Critical Risk):** The error was injected, but the trace returned HTTP 200 (Success) and no error was logged. The app swallowed the error!
*   🟡 **Observable (Medium Risk):** The error was injected, the trace returned HTTP 500 (Fail), but there were no useful logs. The user knows it failed, but the developer has no logs to debug it.
*   🟢 **Debuggable (Low Risk):** The error was injected, the trace returned HTTP 500 (Fail), and the full stack trace was logged. Standard, safe failure.
*   🔵 **Resilient (Perfect):** The error was injected, the trace returned HTTP 200 (Success), because a fallback mechanism (like a cache or retry) successfully saved the operation.
